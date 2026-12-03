package xray

import (
	"context"
	"testing"
	"time"

	"github.com/cedar2025/xboard-node/internal/config"
	"github.com/cedar2025/xboard-node/internal/kernel"
	"github.com/cedar2025/xboard-node/internal/model"
	"github.com/cedar2025/xboard-node/internal/tracker"
)

func TestTrafficGenerationsAndLateDrain(t *testing.T) {
	for _, next := range []int64{50, 100, 150} {
		t.Run(string(rune('A'+next/50)), func(t *testing.T) {
			users := []model.UserSpec{{ID: 1, UUID: "fixture"}}
			x, oldManager := newStatsBackedXray(t, users, newTestDispatcher())
			old := mustRegisterCounter(t, oldManager, counterName(1, "uplink"))
			old.Add(100)
			tr := tracker.New()
			sample := func() int64 {
				t.Helper()
				data, _, _, err := x.GetUserTraffic(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				tr.Process(data, nil, 0)
				return data[1][0]
			}
			if got := sample(); got != 100 {
				t.Fatal(got)
			}
			// Keep the previous generation alive while a new one reports.
			x.mu.Lock()
			oldGen := x.currentTraffic
			x.retireLocked(oldGen)
			newX, mgr := newStatsBackedXray(t, users, nil)
			x.instance = newX.instance
			x.limitDispatcher = nil
			x.currentTraffic = newTrafficGeneration(newX.instance, nil, newX.protocol, users)
			x.mu.Unlock()
			current := mustRegisterCounter(t, mgr, counterName(1, "uplink"))
			current.Add(next)
			if got := sample(); got != 100+next {
				t.Fatal(got)
			}
			old.Add(25)
			if got := sample(); got != 125+next {
				t.Fatal("late", got)
			}
			go x.recycleGeneration(oldGen)
			select {
			case <-oldGen.done:
			case <-time.After(10 * time.Second):
				t.Fatal("retirement did not complete")
			}
			current.Add(5)
			if got := sample(); got != 130+next {
				t.Fatal("retired", got)
			}
			final := x.StopAndCollectTraffic()
			if final[1][0] != 130+next || tr.FlushTraffic()[1][0] != 130+next {
				t.Fatal("final", final)
			}
		})
	}
}

// Exercise actual Xray lifecycle entry points. Unsupported protocol has no
// listener, allowing two in-process generations to overlap without ports.
func TestActualReloadAndUpdateUsersRestartAccounting(t *testing.T) {
	x := New(config.KernelConfig{Type: "xray", LogLevel: "error"})
	nc := &model.NodeSpec{Protocol: "fixture-no-inbound"}
	users := []model.UserSpec{{ID: 1, UUID: "first"}}
	if err := x.Start(nc, users, kernel.TLSCert{}); err != nil {
		t.Fatal(err)
	}
	defer x.Stop()
	manager := x.currentTraffic.manager
	old := mustRegisterCounter(t, manager, counterName(1, "uplink"))
	old.Add(100)
	if data, _, _, _ := x.GetUserTraffic(context.Background()); data[1][0] != 100 {
		t.Fatal(data)
	}
	// Limits-only update takes the ordinary no-restart branch.
	before := x.instance
	if _, _, err := x.UpdateUsers(users); err != nil {
		t.Fatal(err)
	}
	if x.instance != before {
		t.Fatal("unchanged users restarted")
	}
	oldGen := x.currentTraffic
	oldGen.dispatcher = newTestDispatcher()
	oldGen.dispatcher.connCount.Store(1)
	changed := *nc
	changed.ListenIP = "127.0.0.1"
	if err := x.Reload(&changed, users, kernel.TLSCert{}); err != nil {
		t.Fatal(err)
	}
	if x.instance == before {
		t.Fatal("configuration did not restart")
	}
	next := mustRegisterCounter(t, x.currentTraffic.manager, counterName(1, "uplink"))
	next.Add(150)
	old.Add(25) // the old connection emits bytes after the actual Reload.
	if data, _, _, _ := x.GetUserTraffic(context.Background()); data[1][0] != 275 {
		t.Fatal(data)
	}
	oldGen.dispatcher.connCount.Store(0)
	<-oldGen.done
	before = x.instance
	secondGen := x.currentTraffic
	secondGen.dispatcher = newTestDispatcher()
	secondGen.dispatcher.connCount.Store(1)
	if _, _, err := x.UpdateUsers([]model.UserSpec{{ID: 1, UUID: "second"}}); err != nil {
		t.Fatal(err)
	}
	if x.instance == before {
		t.Fatal("unsupported user manager did not restart")
	}
	last := mustRegisterCounter(t, x.currentTraffic.manager, counterName(1, "uplink"))
	last.Add(50)
	next.Add(10) // the fallback restart also leaves its old generation draining.
	secondGen.dispatcher.connCount.Store(0)
	currentGen := x.currentTraffic
	currentGen.dispatcher = newTestDispatcher()
	currentGen.dispatcher.connCount.Store(1)
	stopped := make(chan map[int][2]int64, 1)
	go func() { stopped <- x.StopAndCollectTraffic() }()
	<-currentGen.stop
	last.Add(7) // bytes produced after graceful stop begins must also survive.
	currentGen.dispatcher.connCount.Store(0)
	if final := <-stopped; final[1][0] != 342 {
		t.Fatal(final)
	}
}
