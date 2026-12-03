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
			waitRetired := func(generation *trafficGeneration) {
				t.Helper()
				// During SO_REUSEPORT overlap either listener can accept a new socket.
				// Sample the replacement only after retirement has recorded the old tail.
				select {
				case <-generation.done:
				case <-time.After(3 * time.Second):
					t.Fatal("old listener did not retire")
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
				if err != nil || !bytes.Equal(body, payload) {
					t.Fatalf("echo status %d, length %d, error %v", response.StatusCode, len(body), err)
				}
				if closeErr != nil {
					t.Fatal(closeErr)
				}
				// Xray can account splice traffic after the copy completes, even
				// though the client has already received the response.
				deadline := time.Now().Add(2 * time.Second)
				var got [2]int64
				for {
					traffic, _, _, err := x.GetUserTraffic(context.Background())
					if err != nil {
						t.Fatal(err)
					}
					got = traffic[1]
					if got[0]-last[0] >= int64(size) && got[1]-last[1] >= int64(size) {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("%d bytes echoed but cumulative counters changed from %v to %v", size, last, got)
					}
					time.Sleep(10 * time.Millisecond)
				}
				last = got
			}
			transfer(16 * 1024)
			first := x.currentTraffic
			next := *node
			next.Host = "fixture.example"
			if err := x.Reload(&next, users, kernel.TLSCert{}); err != nil || x.instance == first.instance {
				t.Fatalf("config did not replace listener: %v", err)
			}
			waitRetired(first)
			transfer(32 * 1024)
			second := x.currentTraffic
			users = []model.UserSpec{{ID: 1, UUID: "replacement"}}
			if _, _, err := x.UpdateUsers(users); err != nil || x.instance == second.instance {
				t.Fatalf("user update did not replace listener: %v", err)
			}
			waitRetired(second)
			transfer(8 * 1024)
			if got := x.StopAndCollectTraffic()[1]; got != last {
				t.Fatalf("shutdown counters %v; last sample %v", got, last)
			}
		})
	}
}
