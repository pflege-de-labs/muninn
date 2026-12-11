package syncer

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pflege-de-labs/muninn/internal/remote"
	_ "modernc.org/sqlite"
)

func TestStatsKeyParse(t *testing.T) {
	if m, ok := ParseStatsKey(StatsKey("mach-1")); !ok || m != "mach-1" {
		t.Fatalf("round trip: %q %v", m, ok)
	}
	for _, k := range []string{"stats/x", "ops/m/1-2.age", "stats/a/b.json.age", "stats/.json.age"} {
		if _, ok := ParseStatsKey(k); ok {
			t.Fatalf("accepted %q", k)
		}
	}
}

func TestStatsKeepRemoteRecall(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	dbB := filepath.Join(t.TempDir(), "muninn.db")
	b, sb := machineAt(t, dbB, rd, id)
	m := create(t, a, "recalled elsewhere")
	sync(t, sa)
	sync(t, sb)

	raw, err := sql.Open("sqlite", dbB)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	for _, q := range []string{`UPDATE memories SET updated_at=1`, `UPDATE meta SET value='1' WHERE key='recall_since'`} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := time.Now().Add(-180 * 24 * time.Hour)
	if st, _ := b.Stale(ctx, cutoff); len(st) != 1 {
		t.Fatalf("setup: want m stale on B, got %d", len(st))
	}

	if err := a.Recall(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	sync(t, sa)
	sync(t, sb)
	if st, _ := b.Stale(ctx, cutoff); len(st) != 0 {
		t.Fatalf("m still stale on B: %v", st)
	}
}

type countPut struct {
	remote.ObjectStore
	puts map[string]*atomic.Int32
}

func (c countPut) Put(ctx context.Context, key string, data []byte) error {
	if n := c.puts[key]; n != nil {
		n.Add(1)
	}
	return c.ObjectStore.Put(ctx, key, data)
}

func TestStatsPushedOnlyWhenChanged(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	m := create(t, a, "x")
	key := StatsKey(a.MachineID())
	n := &atomic.Int32{}
	sa.Remote = countPut{sa.Remote, map[string]*atomic.Int32{key: n}}
	if err := a.Recall(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	sync(t, sa)
	sync(t, sa)
	if n.Load() != 1 {
		t.Fatalf("stats puts = %d, want 1", n.Load())
	}
}

func TestStatsErrorDoesNotBlockPush(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	if err := sa.Remote.Put(ctx, StatsKey("other"), []byte("garbage")); err != nil {
		t.Fatal(err)
	}
	create(t, a, "x")
	res, err := sa.Sync(ctx)
	if err == nil || !strings.Contains(err.Error(), "stats") {
		t.Fatalf("err = %v, want stats error", err)
	}
	if res.Pushed != 1 {
		t.Fatalf("pushed = %d", res.Pushed)
	}
	keys, _ := sa.Remote.List(ctx, "ops/")
	if len(keys) != 1 {
		t.Fatalf("segments: %v", keys)
	}
}
