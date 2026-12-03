package traffic

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRejectMalformedPersistedCounters(t *testing.T) {
	id := strings.Repeat("a", 32)
	for _, traffic := range []string{
		`{"0":[1,2]}`, `{"1":[-1,2]}`, `{"1":[1]}`, `{"1":[0,1,2]}`, `{"1":[null,1]}`,
	} {
		raw := fmt.Sprintf(`{"id":%q,"at":1,"traffic":%s}`, id, traffic)
		if _, err := decodeBatch("1-"+id+".json", []byte(raw)); err == nil {
			t.Errorf("accepted malformed counter %s", traffic)
		}
	}
}

func TestCorruptQueueRecoveryAndRemoteRetry(t *testing.T) {
	root := t.TempDir()
	o, err := Open(root, "https://example.invalid", 7)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(o.dir, "0000.json")
	if err = os.WriteFile(corrupt, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		if _, err = o.Store(map[int][2]int64{i: {1, 2}}); err != nil {
			t.Fatal(err)
		}
	}
	failure := errors.New("temporary")
	if err = o.Drain(context.Background(), func(context.Context, Batch) error { return failure }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	bytes, err := os.ReadFile(corrupt + ".corrupt")
	if err != nil || string(bytes) != "{" {
		t.Fatal(string(bytes), err)
	}
	o, err = Open(root, "https://example.invalid", 7)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	send := func(_ context.Context, b Batch) error {
		if seen[b.ID] {
			t.Fatal("duplicate", b.ID)
		}
		seen[b.ID] = true
		return nil
	}
	for i := 0; i < 2; i++ {
		if err = o.Drain(context.Background(), send); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 3 {
		t.Fatal(len(seen))
	}
}
