package controlplane

import (
	"context"
	"github.com/cedar2025/xboard-node/internal/traffic"

	"github.com/cedar2025/xboard-node/internal/devicereport"
	"github.com/cedar2025/xboard-node/internal/model"
)

type EventType string

const (
	EventSyncConfig    EventType = "sync.config"
	EventSyncUsers     EventType = "sync.users"
	EventSyncUserDelta EventType = "sync.user.delta"
	EventSyncDevices   EventType = "sync.devices"
)

type Event struct {
	Type        EventType
	Config      *model.NodeSpec
	Users       []model.UserSpec
	DeltaAction string
	DeltaUsers  []model.UserSpec
	DeviceUsers map[int][]string
}

type StatusChange struct {
	Connected   bool
	NeedsResync bool
}

type APIMetrics struct {
	Success uint64
	Failure uint64
}

type Bootstrap struct {
	PushInterval int
	PullInterval int
	Push         PushClient
	Config       *model.NodeSpec
	Users        []model.UserSpec
	Mailbox      *NodeMailbox
}

type Snapshot struct {
	Config *model.NodeSpec
	Users  []model.UserSpec
}

type ReportPayload struct {
	Context        context.Context
	Traffic        map[int][2]int64
	Alive          map[int][]string
	Online         map[int]int
	ClientAlive    map[int][]string
	ClientSnapshot *devicereport.Snapshot
	CPU            float64
	Mem            [2]uint64
	Swap           [2]uint64
	Disk           [2]uint64
	Metrics        map[string]interface{}
}

type PushClient interface {
	Run(ctx context.Context)
	IsConnected() bool
	SendDeviceReport(devices map[int][]string, clientAlive map[int][]string, snapshot *devicereport.Snapshot) bool
}

type Source interface {
	Initial(ctx context.Context, metricsFn func() map[string]interface{}, events chan<- Event, statuses chan<- StatusChange) (Bootstrap, error)
	Poll(ctx context.Context) (Snapshot, error)
	Discover(ctx context.Context, metricsFn func() map[string]interface{}, events chan<- Event, statuses chan<- StatusChange) (PushClient, error)
	Metrics() APIMetrics
	SupportsPolling() bool
	SupportsDiscovery() bool
}

type Sink interface {
	ReportBatch(context.Context, traffic.Batch) error
	Report(payload ReportPayload) error
	ReportDevices(push PushClient, devices map[int][]string, clientAlive map[int][]string, snapshot *devicereport.Snapshot) bool
	BeginClientReportSession(bootID string) (int64, error)
	SupportsReporting() bool
	SupportsDeviceReports() bool
}

type ControlPlane interface {
	Source
	Sink
}
