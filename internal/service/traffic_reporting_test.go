package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cedar2025/xboard-node/internal/config"
	"github.com/cedar2025/xboard-node/internal/traffic"
)

type stoppingKernel struct{ fakeKernel }

func (k *stoppingKernel) StopAndCollectTraffic() map[int][2]int64 {
	k.Stop()
	return map[int][2]int64{7: {17, 23}}
}

func TestTrafficShutdownAndReplay(t *testing.T) {
	for _, failure := range []string{"lost-ack", "timeout", "disconnected"} {
		t.Run(failure, func(t *testing.T) {
			started := make(chan struct{})
			var first sync.Once
			var healthy atomic.Bool
			var mu sync.Mutex
			attempts := map[string]int{}
			charged := map[string][2]int64{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var p struct {
					Batch  *traffic.Batch  `json:"traffic_batch"`
					Legacy json.RawMessage `json:"traffic"`
				}
				if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
					t.Error(err)
					return
				}
				if p.Legacy != nil {
					t.Error("spooled counters also present in legacy field")
				}
				if p.Batch == nil {
					return
				}
				b := p.Batch
				mu.Lock()
				attempts[b.ID]++
				if healthy.Load() || failure != "disconnected" {
					if previous, ok := charged[b.ID]; ok && previous != b.Traffic[7] {
						t.Error("mutable batch")
					}
					charged[b.ID] = b.Traffic[7]
				}
				mu.Unlock()
				first.Do(func() { close(started) })
				if healthy.Load() {
					w.Header().Set("X-Zolnit-Traffic-Ack", b.ID)
					return
				}
				switch failure {
				case "timeout":
					<-r.Context().Done()
				case "disconnected":
					http.Error(w, "offline", http.StatusServiceUnavailable)
				case "lost-ack":
					w.Header().Set("X-Zolnit-Traffic-Ack", "wrong-batch")
				}
			}))
			defer server.Close()
			dir := t.TempDir()
			cfg := &config.Config{Panel: config.PanelConfig{URL: server.URL, NodeID: 5}, Kernel: config.KernelConfig{Type: "singbox", ConfigDir: dir}}
			makeService := func() *Service {
				s := New(cfg)
				s.kernel = &stoppingKernel{}
				box, err := traffic.Open(dir, server.URL, 5)
				if err != nil {
					t.Fatal(err)
				}
				s.outbox = box
				return s
			}
			s := makeService()
			s.tracker.Process(map[int][2]int64{7: {10, 20}}, nil, 0)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s.pushReportAsync(ctx)
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("first report did not enter transport")
			}
			cancel()
			begin := time.Now()
			if err := s.finishReporting(); err != nil {
				t.Fatal(err)
			}
			if elapsed := time.Since(begin); elapsed > 6*time.Second {
				t.Fatalf("shutdown took %s", elapsed)
			}
			healthy.Store(true)
			next := makeService()
			replayCtx, end := context.WithTimeout(context.Background(), 3*time.Second)
			defer end()
			if err := next.outbox.Drain(replayCtx, next.sink.ReportBatch); err != nil {
				t.Fatal(err)
			}
			if err := next.outbox.Drain(replayCtx, func(context.Context, traffic.Batch) error { t.Fatal("acknowledged file still pending"); return nil }); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			var total [2]int64
			var retries int
			for id, bytes := range charged {
				total[0] += bytes[0]
				total[1] += bytes[1]
				retries += attempts[id] - 1
			}
			if len(charged) != 2 || retries < 1 || total != [2]int64{17, 23} {
				t.Fatalf("batches=%d retries=%d total=%v", len(charged), retries, total)
			}
		})
	}
}
