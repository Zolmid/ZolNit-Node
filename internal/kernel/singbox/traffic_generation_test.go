package singbox

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/cedar2025/xboard-node/internal/config"
	"github.com/cedar2025/xboard-node/internal/model"
	"github.com/cedar2025/xboard-node/internal/tracker"
)

func TestRetirementCountsLateTrafficAndStop(t *testing.T) {
	for _, next := range []int64{50, 100, 150} {
		t.Run(fmt.Sprint(next), func(t *testing.T) {
			s := New(config.KernelConfig{})
			old := NewConnTracker(0)
			old.SetUsers([]model.UserSpec{{ID: 1, UUID: "old"}})
			old.users[1].upload.Add(100)
			current := NewConnTracker(0)
			current.SetUsers([]model.UserSpec{{ID: 1, UUID: "new"}})
			s.connTracker = old
			tr := tracker.New()
			sample := func() int64 {
				t.Helper()
				v, _, _, err := s.GetUserTraffic(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				tr.Process(v, nil, 0)
				return v[1][0]
			}
			if sample() != 100 {
				t.Fatal("initial")
			}
			done := make(chan struct{})
			s.mu.Lock()
			s.retiring = map[*ConnTracker]chan struct{}{old: done}
			s.connTracker = current
			s.mu.Unlock()
			current.users[1].upload.Add(next)
			if got := sample(); got != 100+next {
				t.Fatal(got)
			}
			old.users[1].upload.Add(25)
			if got := sample(); got != 125+next {
				t.Fatal(got)
			}
			// Stop must wait for the retirement callback to fold its final values.
			finished := make(chan map[int][2]int64, 1)
			go func() { finished <- s.StopAndCollectTraffic() }()
			select {
			case <-finished:
				t.Fatal("stop did not wait for old generation")
			case <-time.After(10 * time.Millisecond):
			}
			old.users[1].upload.Add(5)
			s.mu.Lock()
			s.foldTrackerLocked(old)
			delete(s.retiring, old)
			s.mu.Unlock()
			close(done)
			final := <-finished
			tr.Process(final, nil, 0)
			if final[1][0] != 130+next || tr.FlushTraffic()[1][0] != 130+next {
				t.Fatal(final)
			}
		})
	}
}
