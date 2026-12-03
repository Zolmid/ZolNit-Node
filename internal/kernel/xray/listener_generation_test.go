package xray

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/cedar2025/xboard-node/internal/config"
	"github.com/cedar2025/xboard-node/internal/kernel"
	"github.com/cedar2025/xboard-node/internal/model"
	"golang.org/x/net/proxy"
)

func TestPasswordListenerTrafficAcrossReload(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		if _, err := io.Copy(w, r.Body); err != nil {
			t.Errorf("loopback response: %v", err)
		}
	}))
	defer origin.Close()

	for _, protocol := range []string{"socks", "http"} {
		t.Run(protocol, func(t *testing.T) {
			portProbe, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := portProbe.Addr().(*net.TCPAddr)
			if err := portProbe.Close(); err != nil {
				t.Fatal(err)
			}
			x := New(config.KernelConfig{Type: "xray", LogLevel: "error", CustomRoute: []map[string]any{{
				"type": "field", "ip": []string{"127.0.0.1/32"},
				"port": origin.Listener.Addr().(*net.TCPAddr).Port, "outboundTag": "direct",
			}}})
			node := &model.NodeSpec{Protocol: protocol, ListenIP: "127.0.0.1", ServerPort: addr.Port}
			users := []model.UserSpec{{ID: 1, UUID: "fixture"}}
			if err := x.Start(node, users, kernel.TLSCert{}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(x.Stop)

			waitForRetirement := func(generation *trafficGeneration) {
				t.Helper()
				// The old listener may still own a share of the port on Linux.
				// The next transfer must exercise the replacement generation.
				timer := time.NewTimer(2 * time.Second)
				defer timer.Stop()
				select {
				case <-generation.done:
				case <-timer.C:
					t.Fatal("old listener did not retire after the transfer finished")
				}
			}

			var last [2]int64
			transfer := func(size int) {
				t.Helper()
				transport := &http.Transport{DisableKeepAlives: true}
				defer transport.CloseIdleConnections()
				user := users[0].UUID
				if protocol == "socks" {
					dialer, err := proxy.SOCKS5("tcp", addr.String(), &proxy.Auth{User: user, Password: user}, &net.Dialer{Timeout: 5 * time.Second})
					if err != nil {
						t.Fatal(err)
					}
					transport.DialContext = dialer.(proxy.ContextDialer).DialContext
				} else {
					transport.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: addr.String(), User: url.UserPassword(user, user)})
				}

				client := &http.Client{Transport: transport, Timeout: 10 * time.Second}
				payload := bytes.Repeat([]byte("a"), size)
				response, err := client.Post(origin.URL, "application/octet-stream", bytes.NewReader(payload))
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(response.Body)
				closeErr := response.Body.Close()
				if err != nil || response.StatusCode != http.StatusOK || !bytes.Equal(body, payload) {
					t.Fatalf("echo status %d, length %d, error %v", response.StatusCode, len(body), err)
				}
				if closeErr != nil {
					t.Fatal(closeErr)
				}

				// Linux's splice path records downstream bytes when the copy ends.
				// Reading the full HTTP body can finish before that accounting update.
				ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
				defer cancel()
				ticker := time.NewTicker(5 * time.Millisecond)
				defer ticker.Stop()
				for {
					traffic, _, _, err := x.GetUserTraffic(ctx)
					if err != nil {
						t.Fatal(err)
					}
					got := traffic[1]
					if got[0]-last[0] >= int64(size) && got[1]-last[1] >= int64(size) {
						last = got
						return
					}
					select {
					case <-ctx.Done():
						t.Fatalf("%d bytes echoed but cumulative counters changed from %v to %v", size, last, got)
					case <-ticker.C:
					}
				}
			}
			transfer(16 * 1024)
			first := x.currentTraffic
			next := *node
			next.Host = "fixture.example"
			if err := x.Reload(&next, users, kernel.TLSCert{}); err != nil || x.currentTraffic == first {
				t.Fatalf("config did not replace listener: %v", err)
			}
			waitForRetirement(first)
			transfer(32 * 1024)
			second := x.currentTraffic
			users = []model.UserSpec{{ID: 1, UUID: "replacement"}}
			if _, _, err := x.UpdateUsers(users); err != nil || x.currentTraffic == second {
				t.Fatalf("user update did not replace listener: %v", err)
			}
			waitForRetirement(second)
			transfer(8 * 1024)
			if got := x.StopAndCollectTraffic()[1]; got != last {
				t.Fatalf("shutdown counters %v; last sample %v", got, last)
			}
		})
	}
}
