package xray

import (
	"sync"
	"testing"
)

func TestLimitDispatcherSnapshotWithConcurrentConnectionChanges(t *testing.T) {
	dispatcher := newTestDispatcher()
	const email = "limited"
	const stable = "192.0.2.1"
	const changing = "192.0.2.2"
	dispatcher.UpdateLimits(map[string]int{email: 1}, map[string]int{email: 2}, nil)
	if dispatcher.checkDeviceLimit(email, stable, true) {
		t.Fatal("first connection was blocked")
	}

	start := make(chan struct{})
	var active sync.WaitGroup
	active.Go(func() {
		<-start
		for range 3000 {
			dispatcher.checkDeviceLimit(email, changing, true)
			dispatcher.delConn(email, changing)
		}
	})
	close(start)
	defer active.Wait()

	for range 3000 {
		snapshot, _ := dispatcher.GetConnectionState()
		if !snapshot[1][stable] {
			t.Fatal("stable connection dropped from snapshot")
		}
		delete(snapshot[1], stable)
	}
}
