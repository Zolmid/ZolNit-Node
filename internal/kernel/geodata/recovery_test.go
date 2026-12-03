package geodata

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/xtls/xray-core/app/router"
	"google.golang.org/protobuf/proto"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestDownloadValidationAndConcurrentReplacement(t *testing.T) {
	valid, err := proto.Marshal(&router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "ZZ", Cidr: []*router.CIDR{{Ip: []byte{1, 2, 3, 4}, Prefix: 32}}}}})
	if err != nil {
		t.Fatal(err)
	}
	old := httpClient
	defer func() { httpClient = old }()
	var mu sync.Mutex
	body := []byte{}
	calls := 0
	httpClient = &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
	})}
	dir := t.TempDir()
	dst := filepath.Join(dir, "geoip.dat")
	for _, bad := range [][]byte{nil, valid[:len(valid)-1]} {
		body = bad
		if err := ensureFile(dir, "geoip.dat", "https://fixture.invalid"); err == nil {
			t.Fatal("accepted invalid data")
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(dst, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	body = valid
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- ensureFile(dir, "geoip.dat", "https://fixture.invalid") }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err = validateFile(dst, "geoip.dat"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	before := calls
	mu.Unlock()
	if err = ensureFile(dir, "geoip.dat", "https://fixture.invalid"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if before != calls {
		t.Fatal("valid file redownloaded")
	}
}

func TestGeoSiteValidationRejectsTruncation(t *testing.T) {
	data, err := proto.Marshal(&router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "ZZ", Domain: []*router.Domain{{Value: "fixture.invalid"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "geosite.dat")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateFile(path, "geosite.dat"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data[:len(data)-1], 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateFile(path, "geosite.dat"); err == nil {
		t.Fatal("accepted truncated geosite")
	}
}
