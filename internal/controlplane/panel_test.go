package controlplane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/cedar2025/xboard-node/internal/config"
	"github.com/cedar2025/xboard-node/internal/model"
	panelapi "github.com/cedar2025/xboard-node/internal/panel"
)

func TestPanelControlPlaneInitialRejectsInvalidCustomOutbounds(t *testing.T) {
	server := newPanelTestServer(`{"protocol":"shadowsocks","server_port":8388,"custom_outbounds":[{"tag":"proxy","protocol":"socks","proxy_tag":"missing","settings":{"server":"2.2.2.2","server_port":1080}}]}`)
	defer server.Close()

	cp := NewPanelControlPlane(config.PanelConfig{URL: server.URL, Token: "token", NodeID: 1}, config.WSConfig{}, config.KernelConfig{Type: "singbox"})
	_, err := cp.Initial(context.Background(), nil, nil, nil)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `initial config normalize: validate custom outbounds: custom_outbounds[0].proxy_tag references unknown outbound "missing"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPanelControlPlanePollRejectsInvalidCustomOutbounds(t *testing.T) {
	server := newPanelTestServer(`{"protocol":"shadowsocks","server_port":8388,"custom_outbounds":[{"tag":"proxy","protocol":"socks","proxy_tag":"missing","settings":{"server":"2.2.2.2","server_port":1080}}]}`)
	defer server.Close()

	cp := NewPanelControlPlane(config.PanelConfig{URL: server.URL, Token: "token", NodeID: 1}, config.WSConfig{}, config.KernelConfig{Type: "singbox"})
	_, err := cp.Poll(context.Background())
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `poll config normalize: validate custom outbounds: custom_outbounds[0].proxy_tag references unknown outbound "missing"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestTranslateWSEventRejectsInvalidCustomOutbounds(t *testing.T) {
	_, err := TranslateWSEvent(panelapi.WSEvent{
		Type: panelapi.WSEventSyncConfig,
		Config: &panelapi.NodeConfig{
			Protocol:   "shadowsocks",
			ServerPort: 8388,
			CustomOutbounds: []panelapi.OutboundConfig{
				{Tag: "proxy", Protocol: "socks", ProxyTag: "missing", Settings: map[string]any{"server": "2.2.2.2", "server_port": 1080}},
			},
		},
	}, config.KernelConfig{Type: "singbox"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `translate node config: validate custom outbounds: custom_outbounds[0].proxy_tag references unknown outbound "missing"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func newPanelTestServer(configBody string) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/server/handshake", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"websocket":{"enabled":false},"settings":{"push_interval":60,"pull_interval":60}}`))
	})
	mux.HandleFunc("/api/v1/server/UniProxy/config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(configBody))
	})
	mux.HandleFunc("/api/v1/server/UniProxy/user", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"users":[{"id":1,"uuid":"11111111-1111-1111-1111-111111111111"}]}`))
	})
	return httptest.NewServer(mux)
}

func TestTranslateWSEventRejectsUnsupportedProtocolForKernel(t *testing.T) {
	_, err := TranslateWSEvent(panelapi.WSEvent{
		Type: panelapi.WSEventSyncConfig,
		Config: &panelapi.NodeConfig{
			Protocol:   "shadowsocks",
			ServerPort: 8388,
			CustomOutbounds: []panelapi.OutboundConfig{
				{Tag: "hy2", Protocol: "hysteria2", Settings: map[string]any{"server": "2.2.2.2", "server_port": 8443}},
			},
		},
	}, config.KernelConfig{Type: "xray"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), `translate node config: validate custom outbounds: custom_outbounds[0].protocol "hysteria2" is not supported by kernel "xray"`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestTranslateWSEventIDOnlyRemoveAppliesToMachineMailbox(t *testing.T) {
	translated, err := TranslateWSEvent(panelapi.WSEvent{
		Type:        panelapi.WSEventSyncUserDelta,
		DeltaAction: "remove",
		DeltaUsers:  []panelapi.User{{ID: 2}},
		NodeID:      11,
	}, config.KernelConfig{Type: "singbox"})
	if err != nil {
		t.Fatalf("TranslateWSEvent() error = %v", err)
	}
	if len(translated.DeltaUsers) != 1 || translated.DeltaUsers[0].ID != 2 {
		t.Fatalf("translated delta users = %#v, want ID 2", translated.DeltaUsers)
	}

	mailbox := NewNodeMailbox()
	mailbox.SeedBaseline([]model.UserSpec{
		{ID: 1, UUID: "uuid-keep"},
		{ID: 2, UUID: "uuid-remove"},
	}, nil)
	mailbox.MarkReady()
	mailbox.Apply(translated)

	state := mailbox.DrainIfReady()
	if state.NeedsReconcile {
		t.Fatal("ID-only removal should apply without REST reconciliation")
	}
	if !state.HasUsers || len(state.Users) != 1 || state.Users[0].ID != 1 || state.Users[0].UUID != "uuid-keep" {
		t.Fatalf("mailbox users = %#v, want only complete user 1", state.Users)
	}
}

func TestPanelControlPlanePollAcceptsNotModifiedConfigWithChangedUsers(t *testing.T) {
	var userRequest int
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/server/UniProxy/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"config-v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"config-v1"`)
		_, _ = w.Write([]byte(`{"protocol":"vless","server_port":443}`))
	})
	mux.HandleFunc("/api/v1/server/UniProxy/user", func(w http.ResponseWriter, r *http.Request) {
		userRequest++
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"users-v`+strconv.Itoa(userRequest)+`"`)
		_, _ = w.Write([]byte(`{"users":[{"id":` + strconv.Itoa(userRequest) + `,"uuid":"uuid-` + strconv.Itoa(userRequest) + `"}]}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	cp := NewPanelControlPlane(config.PanelConfig{URL: server.URL, Token: "token", NodeID: 1}, config.WSConfig{}, config.KernelConfig{Type: "singbox"})
	first, err := cp.Poll(context.Background())
	if err != nil {
		t.Fatalf("first Poll() error = %v", err)
	}
	if first.Config == nil || len(first.Users) != 1 || first.Users[0].ID != 1 {
		t.Fatalf("first snapshot = %#v", first)
	}

	second, err := cp.Poll(context.Background())
	if err != nil {
		t.Fatalf("second Poll() error = %v", err)
	}
	if second.Config != nil {
		t.Fatalf("second config = %#v, want nil for 304", second.Config)
	}
	if len(second.Users) != 1 || second.Users[0].ID != 2 {
		t.Fatalf("second users = %#v, want changed user snapshot", second.Users)
	}
}
