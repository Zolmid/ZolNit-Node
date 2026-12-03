package tracker

import (
	"testing"
	"time"
)

func TestSamplingActualInterval(t *testing.T) {
	for _, seconds := range []int{5, 10, 30, 37} {
		t.Run(time.Duration(seconds*int(time.Second)).String(), func(t *testing.T) {
			tr := New()
			now := time.Now()
			tr.now = func() time.Time { return now }
			tr.Process(map[int][2]int64{1: {100, 100}}, nil, 0)
			if tr.InboundSpeed() != 0 || tr.OutboundSpeed() != 0 {
				t.Fatal("first sample has no interval")
			}
			now = now.Add(time.Duration(seconds) * time.Second)
			tr.Process(map[int][2]int64{1: {int64(100 + seconds*100), int64(100 + seconds*200)}}, nil, 0)
			if tr.InboundSpeed() != 200 || tr.OutboundSpeed() != 100 {
				t.Fatalf("got %d/%d", tr.InboundSpeed(), tr.OutboundSpeed())
			}
		})
	}
}
