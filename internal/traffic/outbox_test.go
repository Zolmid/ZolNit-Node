package traffic

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cedar2025/xboard-node/internal/config"
)

// TMPDIR can be a bind-mounted data volume on an otherwise read-only node.
// The machine-mode expansion must be the same one used to start the service.
func TestMachineDataDirectory(t *testing.T) {
	root := t.TempDir()
	cfg := &config.Config{Panel: config.PanelConfig{URL: "https://panel.example.test"}, Kernel: config.KernelConfig{ConfigDir: root}, Machine: &config.MachineConfig{}}
	node := cfg.ExpandMachineNode(26, "vless")
	open := func() *Outbox {
		o, err := Open(node.Kernel.ConfigDir, node.Panel.URL, node.Panel.NodeID)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	o := open()
	if filepath.Dir(o.dir) != filepath.Join(root, "node-26") {
		t.Fatal("outbox outside machine data directory", o.dir)
	}
	data := map[int][2]int64{2: {7, 11}}
	if owned, err := o.Store(data); !owned || err != nil {
		t.Fatal(owned, err)
	}
	files, err := filepath.Glob(filepath.Join(root, "node-26", "traffic-*-26", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatal("missing stored batch", files, err)
	}
	info, err := os.Stat(files[0])
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("batch permissions", err)
	}
	count := 0
	if err := open().Drain(context.Background(), func(_ context.Context, b Batch) error {
		count++
		if b.Traffic[2] != data[2] {
			t.Fatal("reopened batch mismatch")
		}
		return nil
	}); err != nil || count != 1 {
		t.Fatal("replay", count, err)
	}
}
