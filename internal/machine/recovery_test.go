package machine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cedar2025/xboard-node/internal/config"
	"github.com/cedar2025/xboard-node/internal/controlplane"
	"github.com/cedar2025/xboard-node/internal/panel"
)

func TestExitedInstanceIdentityAndRemoval(t *testing.T) {
	o := New(&config.Config{Machine: &config.MachineConfig{}})
	old := &nodeHandle{mailbox: controlplane.NewNodeMailbox()}
	current := &nodeHandle{mailbox: controlplane.NewNodeMailbox()}
	o.nodes[7] = current
	o.mailboxes[7] = current.mailbox
	o.wanted[7] = panel.MachineNode{ID: 7}
	o.nodeExited(context.Background(), 7, old)
	if o.nodes[7] != current || o.mailboxes[7] != current.mailbox {
		t.Fatal("old exit removed replacement")
	}
	delete(o.wanted, 7)
	// A stale discovery removal must not stop a replacement either.
	o.stopNode(7, old)
	if o.nodes[7] != current || o.mailboxes[7] != current.mailbox {
		t.Fatal("stale removal stopped replacement")
	}
	o.nodeExited(context.Background(), 7, current)
	if _, ok := o.nodes[7]; ok {
		t.Fatal("exited node retained")
	}
	if _, ok := o.retryAt[7]; ok {
		t.Fatal("removed node scheduled for restart")
	}
}

func TestDeletedNodeDoesNotReturnFromPendingRetry(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/server/machine/nodes" {
			_, _ = w.Write([]byte(`{"nodes":[]}`))
			return
		}
		requests.Add(1)
		http.Error(w, "unexpected node restart", http.StatusInternalServerError)
	}))
	defer server.Close()
	o := New(&config.Config{Machine: &config.MachineConfig{MachineID: 1}, Panel: config.PanelConfig{URL: server.URL}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &nodeHandle{mailbox: controlplane.NewNodeMailbox()}
	o.nodes[7] = h
	o.mailboxes[7] = h.mailbox
	o.wanted[7] = panel.MachineNode{ID: 7}
	o.nodeExited(ctx, 7, h)
	o.rediscover(ctx)
	time.Sleep(1200 * time.Millisecond)
	o.mu.Lock()
	_, running := o.nodes[7]
	o.mu.Unlock()
	if running || requests.Load() != 0 {
		t.Fatal("pending retry resurrected deleted node")
	}
}

func TestStartupFailureRetriesSameDiscoveredNode(t *testing.T) {
	var reads atomic.Int32
	var usersRead atomic.Int32
	var reports atomic.Int32
	var present atomic.Bool
	present.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/server/machine/nodes":
			if present.Load() {
				_, _ = w.Write([]byte(`{"nodes":[{"id":7,"type":"socks","name":"fixture"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"nodes":[]}`))
			}
		case "/api/v2/server/config":
			reads.Add(1)
			_, _ = w.Write([]byte(`{"protocol":"socks","listen_ip":"127.0.0.1","server_port":12345}`))
		case "/api/v2/server/user":
			usersRead.Add(1)
			_, _ = w.Write([]byte(`{"users":[]}`))
		case "/api/v2/server/handshake":
			_, _ = w.Write([]byte(`{"websocket":{"enabled":false},"settings":{"push_interval":60,"pull_interval":60}}`))
		case "/api/v2/server/report":
			reports.Add(1)
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer server.Close()
	root := filepath.Join(t.TempDir(), "spool")
	if err := os.WriteFile(root, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Machine: &config.MachineConfig{MachineID: 1}, Panel: config.PanelConfig{URL: server.URL}, Kernel: config.KernelConfig{Type: "singbox", ConfigDir: root}, Node: config.NodeConfig{TrackInterval: 10, DeviceReportInterval: 30}, WS: config.WSConfig{DiscoveryInterval: 300}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := New(cfg)
	o.rediscover(ctx)
	deadline := time.Now().Add(30 * time.Second)
	for {
		o.mu.Lock()
		_, failed := o.retryAt[7]
		o.mu.Unlock()
		if failed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no failure recorded")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	before := reads.Load()
	for reads.Load() <= before || usersRead.Load() == 0 || reports.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("node was not retried")
		}
		time.Sleep(10 * time.Millisecond)
	}
	o.mu.Lock()
	h := o.nodes[7]
	o.mu.Unlock()
	if h == nil {
		t.Fatal("recovered node has no handle")
	}
	select {
	case <-h.done:
		t.Fatal("recovered node exited")
	default:
	}
	present.Store(false)
	o.rediscover(ctx)
	before = reads.Load()
	time.Sleep(1200 * time.Millisecond)
	o.mu.Lock()
	_, running := o.nodes[7]
	o.mu.Unlock()
	if running || reads.Load() != before {
		t.Fatal("deleted node restarted")
	}
	cancel()
	o.stopAll()
}
