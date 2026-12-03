// Package traffic stores immutable counter batches until their matching panel acknowledgement.
package traffic

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cedar2025/xboard-node/internal/nlog"
)

type Batch struct {
	ID      string           `json:"id"`
	At      int64            `json:"at"`
	Traffic map[int][2]int64 `json:"traffic"`
}

type Outbox struct {
	dir      string
	draining chan struct{}
}

func Open(configDir, panelURL string, nodeID int) (*Outbox, error) {
	identity := sha256.Sum256([]byte(strings.TrimRight(panelURL, "/")))
	dir := filepath.Join(configDir, fmt.Sprintf("traffic-%x-%d", identity[:12], nodeID))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := syncDir(configDir); err != nil {
		return nil, err
	}
	return &Outbox{dir: dir, draining: make(chan struct{}, 1)}, nil
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Store transfers ownership at rename. A directory sync error after rename must
// never put the same bytes back in the tracker under a new batch ID.
func (o *Outbox) Store(data map[int][2]int64) (owned bool, err error) {
	if len(data) == 0 {
		return true, nil
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return false, err
	}
	now := time.Now()
	batch := Batch{ID: hex.EncodeToString(token[:]), At: now.Unix(), Traffic: data}
	tmp, err := os.CreateTemp(o.dir, ".pending-")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(batch)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, closeErr
	}
	path := filepath.Join(o.dir, fmt.Sprintf("%020d-%s.json", now.UnixNano(), batch.ID))
	if err := os.Rename(tmp.Name(), path); err != nil {
		return false, err
	}
	return true, syncDir(o.dir)
}

func decodeBatch(name string, raw []byte) (Batch, error) {
	var record struct {
		ID      string           `json:"id"`
		At      int64            `json:"at"`
		Traffic map[int][]*int64 `json:"traffic"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		return Batch{}, err
	}
	_, err := hex.DecodeString(record.ID)
	if err != nil || len(record.ID) != 32 || record.ID != strings.ToLower(record.ID) ||
		!strings.HasSuffix(name, "-"+record.ID+".json") || record.At <= 0 || len(record.Traffic) == 0 {
		return Batch{}, fmt.Errorf("invalid traffic batch metadata")
	}
	batch := Batch{ID: record.ID, At: record.At, Traffic: make(map[int][2]int64, len(record.Traffic))}
	for id, pair := range record.Traffic {
		if id <= 0 || len(pair) != 2 || pair[0] == nil || pair[1] == nil || *pair[0] < 0 || *pair[1] < 0 {
			return Batch{}, fmt.Errorf("invalid traffic counter")
		}
		batch.Traffic[id] = [2]int64{*pair[0], *pair[1]}
	}
	return batch, nil
}

func (o *Outbox) Drain(ctx context.Context, send func(context.Context, Batch) error) error {
	select {
	case o.draining <- struct{}{}:
		defer func() { <-o.draining }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := syncDir(o.dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(o.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(o.dir, entry.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		b, decodeErr := decodeBatch(entry.Name(), raw)
		if decodeErr != nil {
			// Keep the original bytes in the same directory and filesystem. The
			// suffix removes it from the queue without hiding it from operators.
			quarantine := path + ".corrupt"
			if err := os.Link(path, quarantine); err != nil {
				original, e1 := os.Stat(path)
				copy, e2 := os.Stat(quarantine)
				if !os.IsExist(err) || e1 != nil || e2 != nil || !os.SameFile(original, copy) {
					return fmt.Errorf("quarantine traffic record %s: %w", entry.Name(), err)
				}
			}
			if err := syncDir(o.dir); err != nil {
				return err
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			if err := syncDir(o.dir); err != nil {
				return err
			}
			nlog.Core().Warn("quarantined invalid traffic spool record", "file", entry.Name(), "error", decodeErr)
			continue
		}
		if err := send(ctx, b); err != nil {
			return err
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return syncDir(o.dir)
}
