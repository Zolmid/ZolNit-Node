package geodata

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/cedar2025/xboard-node/internal/nlog"
	"github.com/xtls/xray-core/app/router"
	"google.golang.org/protobuf/proto"
)

const (
	singboxGeoIPURL   = "https://github.com/SagerNet/sing-geoip/releases/latest/download/geoip.db"
	singboxGeoSiteURL = "https://github.com/SagerNet/sing-geosite/releases/latest/download/geosite.db"
	xrayGeoIPURL      = "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat"
	xrayGeoSiteURL    = "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geosite.dat"
)

var httpClient = &http.Client{Timeout: 10 * time.Minute}

func Ensure(dir string, needGeoIP, needGeoSite bool, kernelType string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create geo_data_dir %q: %w", dir, err)
	}

	type entry struct {
		name string
		url  string
	}

	var files []entry
	if kernelType == "singbox" {
		if needGeoIP {
			files = append(files, entry{"geoip.db", singboxGeoIPURL})
		}
		if needGeoSite {
			files = append(files, entry{"geosite.db", singboxGeoSiteURL})
		}
	} else {
		if needGeoIP {
			files = append(files, entry{"geoip.dat", xrayGeoIPURL})
		}
		if needGeoSite {
			files = append(files, entry{"geosite.dat", xrayGeoSiteURL})
		}
	}

	var firstErr error
	for _, f := range files {
		if err := ensureFile(dir, f.name, f.url); err != nil {
			nlog.Core().Warn("geo database auto-download failed", "file", f.name, "error", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func ensureFile(dir, name, url string) error {
	dst := filepath.Join(dir, name)
	if err := validateFile(dst, name); err == nil {
		return nil
	}
	nlog.Core().Info("geo database missing, downloading automatically", "file", name, "url", url)
	if err := atomicDownload(dst, url); err != nil {
		return err
	}
	if fi, err := os.Stat(dst); err == nil {
		nlog.Core().Info("geo database ready", "file", name, "size_kb", fi.Size()/1024)
	}
	return nil
}

func atomicDownload(dst, url string) error {
	resp, err := httpClient.Get(url)
	if err != nil {
		return fmt.Errorf("http get %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status from %s: %s", url, resp.Status)
	}

	f, err := os.CreateTemp(filepath.Dir(dst), ".geodata-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)

	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return fmt.Errorf("write geo database: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("sync geo database: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := validateFile(tmp, filepath.Base(dst)); err != nil {
		return fmt.Errorf("invalid downloaded geo database: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return fmt.Errorf("rename to destination: %w", err)
	}
	return nil
}

func validateFile(path, name string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return fmt.Errorf("empty database")
	}
	switch name {
	case "geoip.dat":
		var db router.GeoIPList
		if err := proto.Unmarshal(data, &db); err != nil {
			return err
		}
		for _, e := range db.Entry {
			if e != nil && e.CountryCode != "" {
				for _, c := range e.Cidr {
					if c != nil && (len(c.Ip) == 4 || len(c.Ip) == 16) && c.Prefix <= uint32(len(c.Ip)*8) {
						return nil
					}
				}
			}
		}
	case "geosite.dat":
		var db router.GeoSiteList
		if err := proto.Unmarshal(data, &db); err != nil {
			return err
		}
		for _, e := range db.Entry {
			if e != nil && e.CountryCode != "" {
				for _, d := range e.Domain {
					if d != nil && d.Value != "" {
						return nil
					}
				}
			}
		}
	default:
		// Legacy sing-box database formats are not parsed by Xray. Preserve
		// their existing non-empty file behaviour until a parser is available.
		return nil
	}
	return fmt.Errorf("database has no usable entries")
}
