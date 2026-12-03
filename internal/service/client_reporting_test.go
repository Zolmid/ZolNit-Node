package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cedar2025/xboard-node/internal/controlplane"
	"github.com/cedar2025/xboard-node/internal/devicereport"
	"github.com/cedar2025/xboard-node/internal/tracker"
)

type identitySink struct {
	controlplane.Sink
	begin   func() (int64, error)
	reports []controlplane.ReportPayload
	accept  bool
}

func (s *identitySink) BeginClientReportSession(string) (int64, error) { return s.begin() }
func (s *identitySink) ReportDevices(_ controlplane.PushClient, legacy map[int][]string, official map[int][]string, snapshot *devicereport.Snapshot) bool {
	s.reports = append(s.reports, controlplane.ReportPayload{Alive: legacy, ClientAlive: official, ClientSnapshot: snapshot})
	return s.accept
}

type connectedPush struct{ controlplane.PushClient }

func (connectedPush) IsConnected() bool { return true }

func TestOptionalDeviceSessionNeverBlocksTrackingAndHasRetryCooldown(t *testing.T) {
	started, release, returned := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	sink := &identitySink{begin: func() (int64, error) {
		calls.Add(1)
		close(started)
		<-release
		return 0, errors.New("old panel does not support device identities")
	}}
	s := &Service{sink: sink, clientAlive: map[int][]string{}}
	go func() { s.ensureClientReportSession(context.Background()); close(returned) }()
	select {
	case <-returned:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("optional handshake blocked the main loop")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("handshake did not start")
	}
	if !s.metricsMu.TryLock() {
		close(release)
		t.Fatal("network request holds the metrics lock")
	}
	s.metricsMu.Unlock()
	s.ensureClientReportSession(context.Background())
	close(release)
	deadline := time.Now().Add(time.Second)
	for s.clientSessionActive.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.clientSessionActive.Load() {
		t.Fatal("handshake did not finish")
	}
	s.ensureClientReportSession(context.Background())
	if calls.Load() != 1 {
		t.Fatal("unsupported optional endpoint has no retry cooldown")
	}
	if s.clientGeneration != 0 {
		t.Fatal("failed handshake fabricated a generation")
	}
}

func TestLegacyDeviceReportDoesNotRequireOfficialSession(t *testing.T) {
	sink := &identitySink{accept: true}
	s := &Service{sink: sink, wsClient: connectedPush{}, tracker: tracker.New()}
	s.tracker.Process(nil, map[int]map[string]bool{42: {"198.51.100.8": true}}, 1)
	s.sendDeviceBatch()
	if len(sink.reports) != 1 || len(sink.reports[0].Alive[42]) != 1 {
		t.Fatal("legacy IP reporting was blocked by optional identity handshake")
	}
	if sink.reports[0].ClientAlive != nil || sink.reports[0].ClientSnapshot != nil {
		t.Fatal("legacy report fabricated official identities")
	}
}

func TestEmptyOfficialSnapshotRenewsAndFailedWSSendFallsBack(t *testing.T) {
	sink := &identitySink{accept: true}
	s := &Service{sink: sink, wsClient: connectedPush{}, tracker: tracker.New(), clientAlive: map[int][]string{},
		clientSnapshot: &devicereport.Snapshot{BootID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Generation: 1, Sequence: 1, ObservedAtMS: 1}}
	s.sendDeviceBatch()
	s.clientSnapshot.Sequence++
	sink.accept = false
	s.sendDeviceBatch()
	if len(sink.reports) != 2 || sink.reports[1].ClientAlive == nil || sink.reports[1].ClientSnapshot.Sequence != 2 {
		t.Fatal("empty observations stopped refreshing node evidence")
	}
	if !s.clientWSFallback {
		t.Fatal("failed WS enqueue did not permit HTTP fallback")
	}
	sink.accept = true
	s.clientSnapshot.Sequence++
	s.sendDeviceBatch()
	if s.clientWSFallback {
		t.Fatal("successful WS recovery did not leave HTTP fallback")
	}
}
