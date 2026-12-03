package singbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"context"
	"github.com/cedar2025/xboard-node/internal/config"
	"github.com/cedar2025/xboard-node/internal/kernel"
	"github.com/cedar2025/xboard-node/internal/model"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing/service"
)

func TestReloadPreservesRuleSetDomainMatch(t *testing.T) {
	customPath := filepath.Join(t.TempDir(), "route.json")
	custom := `{"route":{"rules":[{"rule_set":["cn"],"outbound":"direct"}],"rule_set":[{"type":"inline","tag":"cn","rules":[{"domain_suffix":["myip.ipip.net","baidu.com"]}]}]}}`
	if err := os.WriteFile(customPath, []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	s := New(config.KernelConfig{Type: "singbox", LogLevel: "error", CustomConfig: customPath})
	nc := &model.NodeSpec{Protocol: "socks", ListenIP: "127.0.0.1", ServerPort: 0}
	users := []model.UserSpec{{ID: 1, UUID: "test-user"}}
	if err := s.Start(nc, users, kernel.TLSCert{}); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	assertMatch := func(stage, domain string) {
		t.Helper()
		router := service.FromContext[adapter.Router](s.ctx)
		metadata := adapter.InboundContext{Domain: domain}
		if !router.Rules()[0].Match(&metadata) {
			t.Fatalf("%s: rule-set domain no longer matches", stage)
		}
	}
	assertMatch("initial start", "myip.ipip.net")
	originalBox := s.box
	s.connTracker.users[1].upload.Add(100)
	for i := 0; i < 2; i++ {
		if err := s.Reload(nc, users, kernel.TLSCert{}); err != nil {
			t.Fatal(err)
		}
		assertMatch("reload", "myip.ipip.net")
		if s.box != originalBox {
			t.Fatal("unchanged route restarted the box")
		}
	}
	changed := strings.ReplaceAll(custom, "myip.ipip.net", "new-cn.example")
	if err := os.WriteFile(customPath, []byte(changed), 0600); err != nil {
		t.Fatal(err)
	}
	oldUser := s.connTracker.users[1]
	oldUser.addConn("127.0.0.1", "")
	go func() {
		time.Sleep(50 * time.Millisecond)
		oldUser.upload.Add(25)
		oldUser.removeConn("127.0.0.1", "")
	}()
	if err := s.Reload(nc, users, kernel.TLSCert{}); err != nil {
		t.Fatal(err)
	}
	assertMatch("changed rule-set reload", "new-cn.example")
	if s.box == originalBox {
		t.Fatal("changed rule-set route reused the unsafe router")
	}
	s.connTracker.users[1].upload.Add(150)
	traffic, _, _, err := s.GetUserTraffic(context.Background())
	if err != nil || traffic[1][0] != 275 {
		t.Fatalf("replacement traffic: %v %v", traffic, err)
	}
	if final := s.StopAndCollectTraffic(); final[1][0] != 275 {
		t.Fatalf("shutdown traffic: %v", final)
	}
}
