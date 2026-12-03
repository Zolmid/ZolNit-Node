package xray

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cedar2025/xboard-node/internal/config"
	"github.com/cedar2025/xboard-node/internal/kernel"
	"github.com/cedar2025/xboard-node/internal/model"
	"github.com/xtls/xray-core/app/router"
	"google.golang.org/protobuf/proto"
)

func TestStartRequiresAndUsesValidGeoDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "geo")
	if err := os.WriteFile(dir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	x := New(config.KernelConfig{Type: "xray", GeoDataDir: dir, LogLevel: "error"})
	nc := &model.NodeSpec{Protocol: "fixture-no-inbound", Routes: []model.RouteRule{{Match: []string{"geoip:zz"}, Action: "block"}}}
	if err := x.Start(nc, nil, kernel.TLSCert{}); err == nil || !strings.Contains(err.Error(), "prepare xray geodata") {
		t.Fatalf("missing startup error: %v", err)
	}
	if x.IsRunning() {
		t.Fatal("started with unavailable database")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := proto.Marshal(&router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "ZZ", Cidr: []*router.CIDR{{Ip: []byte{1, 2, 3, 4}, Prefix: 32}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "geoip.dat"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XRAY_LOCATION_ASSET", dir)
	if err = x.Start(nc, nil, kernel.TLSCert{}); err != nil {
		t.Fatal(err)
	}
	if !x.IsRunning() {
		t.Fatal("valid database did not start")
	}
	x.Stop()
}

func TestCustomRoutingRequiresGeoDatabase(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(dir, "custom.json")
	if err := os.WriteFile(custom, []byte(`{"routing":{"rules":[{"type":"field","domain":["geosite:fixture"],"outboundTag":"block"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cases := []config.KernelConfig{
		{Type: "xray", GeoDataDir: blocked, CustomRoute: []map[string]any{{"type": "field", "ip": []string{"geoip:fixture"}, "outboundTag": "block"}}},
		{Type: "xray", GeoDataDir: blocked, CustomConfig: custom},
	}
	for _, cfg := range cases {
		x := New(cfg)
		err := x.Start(&model.NodeSpec{Protocol: "fixture-no-inbound"}, nil, kernel.TLSCert{})
		if err == nil || !strings.Contains(err.Error(), "prepare xray geodata") {
			t.Fatalf("custom route did not require geodata: %v", err)
		}
	}
}
