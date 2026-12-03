package singbox

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/cedar2025/xboard-node/internal/config"
	"github.com/cedar2025/xboard-node/internal/kernel"
	"github.com/cedar2025/xboard-node/internal/model"
	"github.com/sagernet/sing-box/adapter"
	singM "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"golang.org/x/time/rate"
)

func TestSingBoxCapabilities(t *testing.T) {
	s := New(config.KernelConfig{Type: "sing-box"})
	caps := s.Capabilities()
	if !caps.PerUserSpeedLimit || !caps.DeviceLimit || !caps.AliveIPTracking || !caps.ForceCloseUser {
		t.Fatalf("unexpected sing-box capabilities: %+v", caps)
	}
	if caps.BuiltInTrafficStats || caps.ForceCloseConnection {
		t.Fatalf("unexpected sing-box capabilities: %+v", caps)
	}
	protocols := s.Protocols()
	found := false
	for _, protocol := range protocols {
		if protocol == "hysteria" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Protocols() missing hysteria: %v", protocols)
	}
}

func TestSingBoxStartHY2AndRealityFactories(t *testing.T) {
	hysteriaTLS := localTLSFixture(t)
	realityPrivateKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate Reality key: %v", err)
	}

	cases := []struct {
		name string
		node *model.NodeSpec
		tls  kernel.TLSCert
	}{
		{
			name: "Hysteria2 QUIC",
			node: &model.NodeSpec{Protocol: "hysteria", ListenIP: "127.0.0.1", ServerPort: 0, Version: 2},
			tls:  hysteriaTLS,
		},
		{
			name: "VLESS Reality",
			node: &model.NodeSpec{
				Protocol: "vless", ListenIP: "127.0.0.1", ServerPort: 0, TLS: 2,
				TLSSettings: map[string]any{
					"private_key": base64.RawURLEncoding.EncodeToString(realityPrivateKey.Bytes()),
					"short_id":    "a1b2c3d4",
					"dest":        "127.0.0.1:443",
					"server_name": "example.com",
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := New(config.KernelConfig{Type: "singbox", LogLevel: "error"})
			err := s.Start(tc.node, []model.UserSpec{{ID: 1, UUID: "test-user"}}, tc.tls)
			if err != nil {
				if strings.Contains(err.Error(), "QUIC is not included in this build") ||
					strings.Contains(err.Error(), "uTLS, which is required by reality is not included in this build") {
					t.Skipf("runtime factory check requires release build tags: %v", err)
				}
				t.Fatalf("Start() failed to construct and start inbound: %v", err)
			}
			if !s.IsRunning() {
				t.Fatal("Start() returned nil but kernel is not running")
			}
			s.Stop()
		})
	}
}

func localTLSFixture(t *testing.T) kernel.TLSCert {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer server.Close()

	certificate := server.TLS.Certificates[0]
	privateKey, err := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	if err != nil {
		t.Fatalf("encode test TLS private key: %v", err)
	}
	return kernel.TLSCert{
		CertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Certificate[0]}),
		KeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateKey}),
	}
}

type testConn struct {
	closed bool
	reads  [][]byte
	writes [][]byte
}

func (c *testConn) Read(b []byte) (int, error) {
	if len(c.reads) == 0 {
		return 0, errors.New("eof")
	}
	chunk := c.reads[0]
	c.reads = c.reads[1:]
	n := copy(b, chunk)
	return n, nil
}

func (c *testConn) Write(b []byte) (int, error) {
	cp := append([]byte(nil), b...)
	c.writes = append(c.writes, cp)
	return len(b), nil
}

func (c *testConn) Close() error                     { c.closed = true; return nil }
func (c *testConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *testConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *testConn) SetDeadline(time.Time) error      { return nil }
func (c *testConn) SetReadDeadline(time.Time) error  { return nil }
func (c *testConn) SetWriteDeadline(time.Time) error { return nil }

type testPacketConn struct {
	N.PacketConn
	closed bool
}

func (c *testPacketConn) Close() error { c.closed = true; return nil }

func testInboundContext(uuid, ip string) adapter.InboundContext {
	return adapter.InboundContext{
		User:   uuid,
		Source: singM.Socksaddr{Addr: netip.MustParseAddr(ip)},
	}
}

func TestConnTrackerRoutedConnectionTracksTrafficAndAliveIPs(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUserMap(map[string]int{"uuid-1": 1})
	base := &testConn{reads: [][]byte{[]byte("hello")}}

	wrapped := tracker.RoutedConnection(context.Background(), base, testInboundContext("uuid-1", "1.1.1.1"), nil, nil)

	buf := make([]byte, 16)
	n, err := wrapped.Read(buf)
	if err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if n != 5 {
		t.Fatalf("Read() bytes = %d, want 5", n)
	}
	if _, err := wrapped.Write([]byte("bye")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	traffic, aliveIPs, connCount := tracker.GetUserTraffic()
	if got := traffic[1]; got != [2]int64{5, 3} {
		t.Fatalf("traffic[1] = %v, want [5 3]", got)
	}
	if !aliveIPs[1]["1.1.1.1"] {
		t.Fatal("expected alive IP to include source address")
	}
	if connCount != 1 {
		t.Fatalf("connCount = %d, want 1", connCount)
	}

	if err := wrapped.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	_, aliveIPs, connCount = tracker.GetUserTraffic()
	if aliveIPs[1] != nil {
		t.Fatalf("aliveIPs after close = %v, want nil", aliveIPs[1])
	}
	if connCount != 0 {
		t.Fatalf("connCount after close = %d, want 0", connCount)
	}
}

func TestConnTrackerRoutedConnectionRejectsWhenDeviceLimitExceeded(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUserMap(map[string]int{"uuid-1": 1})
	tracker.SetDeviceLimitFunc(func(uuid string) (int, bool) {
		if uuid != "uuid-1" {
			return 0, false
		}
		return 1, true
	})

	first := &testConn{}
	wrapped1 := tracker.RoutedConnection(context.Background(), first, testInboundContext("uuid-1", "1.1.1.1"), nil, nil)
	if wrapped1 == first {
		t.Fatal("expected first connection to be wrapped")
	}

	second := &testConn{}
	wrapped2 := tracker.RoutedConnection(context.Background(), second, testInboundContext("uuid-1", "2.2.2.2"), nil, nil)
	if wrapped2 != second {
		t.Fatal("expected rejected connection to be returned unwrapped")
	}
	if !second.closed {
		t.Fatal("expected rejected connection to be closed")
	}
}

func TestConnTrackerCheckDeviceGateMergesFreshGlobalDevices(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUserMap(map[string]int{"uuid-1": 1})
	us := tracker.users[1]
	us.addConn("1.1.1.1", "")
	tracker.UpdateGlobalDevices(map[int][]string{1: {"9.9.9.9"}})

	if tracker.checkDeviceGate(us, 1, "2.2.2.2", 2) {
		t.Fatal("expected lexicographically earlier candidate to remain allowed")
	}
	if !tracker.checkDeviceGate(us, 1, "99.99.99.99", 2) {
		t.Fatal("expected merged local+global device state to reject lexicographically later third device")
	}
	if tracker.checkDeviceGate(us, 1, "1.1.1.1", 2) {
		t.Fatal("existing local IP should still be allowed")
	}
	if tracker.checkDeviceGate(us, 1, "9.9.9.9", 2) {
		t.Fatal("existing global IP should still be allowed")
	}
}

func TestConnTrackerCloseByIDClosesTrackedConnection(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUserMap(map[string]int{"uuid-1": 1})
	base := &testConn{}
	wrapped := tracker.RoutedConnection(context.Background(), base, testInboundContext("uuid-1", "1.1.1.1"), nil, nil)
	tracked, ok := wrapped.(*trackedConn)
	if !ok {
		t.Fatalf("wrapped type = %T, want *trackedConn", wrapped)
	}
	if !tracker.CloseByID(tracked.connID) {
		t.Fatal("CloseByID() = false, want true")
	}
	if !base.closed {
		t.Fatal("expected underlying connection to be closed")
	}
}

func TestConnTrackerRevokesRemovedUserTCPAndPacketConnections(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUserMap(map[string]int{"removed": 1, "kept": 2})

	tcpBase := &testConn{}
	tcp := tracker.RoutedConnection(context.Background(), tcpBase, testInboundContext("removed", "1.1.1.1"), nil, nil)
	packetBase := &testPacketConn{}
	packet := tracker.RoutedPacketConnection(context.Background(), packetBase, testInboundContext("removed", "1.1.1.1"), nil, nil)
	keptBase := &testConn{}
	kept := tracker.RoutedConnection(context.Background(), keptBase, testInboundContext("kept", "2.2.2.2"), nil, nil)

	// Replacing the complete UUID map represents RemoveUsers and UpdateUsers.
	updated := make(chan struct{})
	go func() {
		tracker.SetUserMap(map[string]int{"kept": 2})
		close(updated)
	}()
	select {
	case <-updated:
	case <-time.After(time.Second):
		t.Fatal("SetUserMap deadlocked while closing tracked connections")
	}
	if !tcpBase.closed || !packetBase.closed {
		t.Fatalf("removed user's connections not closed: TCP=%v packet=%v", tcpBase.closed, packetBase.closed)
	}
	if keptBase.closed {
		t.Fatal("unrelated user's connection was closed")
	}
	if _, err := tcp.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("continued TCP Read() error = %v, want net.ErrClosed", err)
	}
	if _, err := packet.ReadPacket(nil); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("continued packet ReadPacket() error = %v, want net.ErrClosed", err)
	}
	if err := packet.WritePacket(nil, singM.Socksaddr{}); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("continued packet WritePacket() error = %v, want net.ErrClosed", err)
	}

	// An existing authenticated QUIC session can present the old UUID for a
	// newly opened stream; the tracker must reject that stale route as well.
	newStream := &testConn{}
	if got := tracker.RoutedConnection(context.Background(), newStream, testInboundContext("removed", "1.1.1.1"), nil, nil); got != newStream {
		t.Fatalf("removed user's new stream returned %T, want rejected base conn", got)
	}
	if !newStream.closed {
		t.Fatal("new stream for removed UUID was not closed")
	}

	_ = kept.Close()
}

func TestConnTrackerCloseByUUIDAllowsLaterConnections(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUserMap(map[string]int{"uuid-1": 1})
	base := &testConn{}
	wrapped := tracker.RoutedConnection(context.Background(), base, testInboundContext("uuid-1", "1.1.1.1"), nil, nil)
	packetBase := &testPacketConn{}
	packet := tracker.RoutedPacketConnection(context.Background(), packetBase, testInboundContext("uuid-1", "1.1.1.1"), nil, nil)
	if got := tracker.CloseByUUID("uuid-1"); got != 2 {
		t.Fatalf("CloseByUUID() = %d, want 2", got)
	}
	if !base.closed || !packetBase.closed {
		t.Fatalf("CloseByUUID did not close both transports: TCP=%v packet=%v", base.closed, packetBase.closed)
	}
	if _, err := wrapped.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("revoked connection Read() error = %v, want net.ErrClosed", err)
	}
	if _, err := packet.ReadPacket(nil); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("revoked packet ReadPacket() error = %v, want net.ErrClosed", err)
	}
	newBase := &testConn{}
	if got := tracker.RoutedConnection(context.Background(), newBase, testInboundContext("uuid-1", "1.1.1.1"), nil, nil); got == newBase {
		t.Fatal("later authenticated connection was rejected after kick")
	}
}

func TestConnTrackerRemovalWinsConnectionRegistrationRace(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUserMap(map[string]int{"uuid-1": 1})
	entered := make(chan struct{})
	resume := make(chan struct{})
	tracker.SetSpeedLimitFunc(func(string) *rate.Limiter {
		close(entered)
		<-resume
		return nil
	})

	base := &testConn{}
	result := make(chan net.Conn, 1)
	go func() {
		result <- tracker.RoutedConnection(context.Background(), base, testInboundContext("uuid-1", "1.1.1.1"), nil, nil)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("connection did not reach registration window")
	}
	tracker.SetUserMap(map[string]int{})
	close(resume)
	select {
	case got := <-result:
		if got != base || !base.closed {
			t.Fatalf("racing route = (%T, closed=%v), want rejected and closed", got, base.closed)
		}
	case <-time.After(time.Second):
		t.Fatal("racing connection registration did not finish")
	}
}

func TestConnTrackerRemovalIsScopedPerInstanceForSharedUUID(t *testing.T) {
	instanceA := NewConnTracker(0)
	instanceA.SetUserMap(map[string]int{"shared-uuid": 10})
	instanceB := NewConnTracker(0)
	instanceB.SetUserMap(map[string]int{"shared-uuid": 20})

	connA := &testConn{}
	instanceA.RoutedConnection(context.Background(), connA, testInboundContext("shared-uuid", "1.1.1.1"), nil, nil)
	connB := &testConn{}
	instanceB.RoutedConnection(context.Background(), connB, testInboundContext("shared-uuid", "2.2.2.2"), nil, nil)

	instanceA.SetUserMap(map[string]int{})
	if !connA.closed {
		t.Fatal("removed instance's connection was not closed")
	}
	if connB.closed {
		t.Fatal("same UUID connection in another instance was closed")
	}
}

func TestConnTrackerClientDevicesAreCredentialQualified(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUsers([]model.UserSpec{
		{ID: 42, UUID: "install-a", ClientDeviceID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		{ID: 42, UUID: "install-b", ClientDeviceID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
	})
	// Same NAT must not collapse two authenticated installs; one install may
	// use multiple source IPs/nodes without becoming multiple devices.
	a1, a2, b := &testConn{}, &testConn{}, &testConn{}
	tracker.RoutedConnection(context.Background(), a1, testInboundContext("install-a", "203.0.113.9"), nil, nil)
	tracker.RoutedConnection(context.Background(), a2, testInboundContext("install-a", "2001:db8::9"), nil, nil)
	tracker.RoutedConnection(context.Background(), b, testInboundContext("install-b", "203.0.113.9"), nil, nil)

	_, legacyAlive, _ := tracker.GetUserTraffic()
	if len(legacyAlive) != 0 {
		t.Fatalf("custom credentials leaked into legacy IP alive map: %#v", legacyAlive)
	}
	if got := tracker.ClientAlive()[42]; len(got) != 2 || got[0] != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" || got[1] != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("client alive = %#v, want two credential-mapped installs", got)
	}
	tracker.SetUsers([]model.UserSpec{{ID: 42, UUID: "install-b", ClientDeviceID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}})
	if !a1.closed || !a2.closed || b.closed {
		t.Fatalf("credential revoke scope: a1=%v a2=%v b=%v", a1.closed, a2.closed, b.closed)
	}
	if got := tracker.ClientAlive()[42]; len(got) != 1 || got[0] != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("client alive after revoke = %#v", got)
	}
}

func TestConnTrackerKeepsLegacyAccountPathsAlongsideOfficialDevices(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUsers([]model.UserSpec{
		{ID: 42, UUID: "third-party-legacy"},
		{ID: 42, UUID: "official-a", ClientDeviceID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		{ID: 42, UUID: "official-b", ClientDeviceID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
	})
	legacyTCP := &testConn{reads: [][]byte{[]byte("legacy")}}
	legacyUDP := &testPacketConn{}
	legacyTracked := tracker.RoutedConnection(context.Background(), legacyTCP, testInboundContext("third-party-legacy", "198.51.100.9"), nil, nil)
	if legacyTracked == legacyTCP {
		t.Fatal("legacy TCP credential was rejected")
	}
	if got := tracker.RoutedPacketConnection(context.Background(), legacyUDP, testInboundContext("third-party-legacy", "2001:db8::9"), nil, nil); got == legacyUDP {
		t.Fatal("legacy UDP credential was rejected")
	}
	officialA := &testConn{}
	officialB := &testConn{}
	tracker.RoutedConnection(context.Background(), officialA, testInboundContext("official-a", "198.51.100.9"), nil, nil)
	tracker.RoutedConnection(context.Background(), officialB, testInboundContext("official-b", "198.51.100.9"), nil, nil)
	if _, err := legacyTracked.Read(make([]byte, 16)); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyTracked.Write([]byte("traffic")); err != nil {
		t.Fatal(err)
	}
	traffic, alive, _ := tracker.GetUserTraffic()
	if got := traffic[42]; got != [2]int64{6, 7} {
		t.Fatalf("legacy account traffic=%v", got)
	}
	if !alive[42]["198.51.100.9"] || !alive[42]["2001:db8::9"] {
		t.Fatalf("legacy IP state lost: %#v", alive[42])
	}
	if got := tracker.ClientAlive()[42]; len(got) != 2 {
		t.Fatalf("official device count=%#v", got)
	}
	tracker.SetUsers([]model.UserSpec{{ID: 42, UUID: "third-party-legacy"}, {ID: 42, UUID: "official-b", ClientDeviceID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}})
	if !officialA.closed || legacyTCP.closed || legacyUDP.closed || officialB.closed {
		t.Fatalf("scoped removal legacyTCP=%v legacyUDP=%v officialA=%v officialB=%v", legacyTCP.closed, legacyUDP.closed, officialA.closed, officialB.closed)
	}
	if got := tracker.ClientAlive()[42]; len(got) != 1 || got[0] != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("remaining official devices=%#v", got)
	}
}

func TestConnTrackerRateLimitHonorsContextCancellation(t *testing.T) {
	tracker := NewConnTracker(0)
	tracker.SetUserMap(map[string]int{"uuid-1": 1})
	tracker.SetSpeedLimitFunc(func(uuid string) *rate.Limiter {
		if uuid != "uuid-1" {
			return nil
		}
		return rate.NewLimiter(rate.Limit(1), 1)
	})

	readCtx, cancelRead := context.WithCancel(context.Background())
	readBase := &testConn{reads: [][]byte{[]byte("a"), []byte("a")}}
	readTracked := tracker.RoutedConnection(readCtx, readBase, testInboundContext("uuid-1", "1.1.1.1"), nil, nil).(*trackedConn)
	buf := make([]byte, 8)
	if n, err := readTracked.Read(buf); err != nil || n != 1 {
		t.Fatalf("first Read() = (%d, %v), want (1, nil)", n, err)
	}
	cancelRead()
	if n, err := readTracked.Read(buf); !errors.Is(err, context.Canceled) || n != 1 {
		t.Fatalf("second Read() = (%d, %v), want (1, context canceled)", n, err)
	}

	writeCtx, cancelWrite := context.WithCancel(context.Background())
	writeBase := &testConn{}
	writeTracked := tracker.RoutedConnection(writeCtx, writeBase, testInboundContext("uuid-1", "1.1.1.2"), nil, nil).(*trackedConn)
	if n, err := writeTracked.Write([]byte("a")); err != nil || n != 1 {
		t.Fatalf("first Write() = (%d, %v), want (1, nil)", n, err)
	}
	cancelWrite()
	if n, err := writeTracked.Write([]byte("a")); !errors.Is(err, context.Canceled) || n != 0 {
		t.Fatalf("second Write() = (%d, %v), want (0, context canceled)", n, err)
	}
}
