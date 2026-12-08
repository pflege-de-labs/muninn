package syncer

import (
	"testing"
	"time"

	"filippo.io/age"
	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

func newIdentity(t *testing.T) *age.X25519Identity {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func sampleOps() []store.Op {
	now := time.Unix(0, 1_700_000_000_000_000_000).UTC()
	return []store.Op{
		{Seq: 1, Memory: memory.Memory{ID: "m1", Title: "t", Body: "b", Applicability: "a", Kind: memory.KindGotcha,
			Tags: []string{"x"}, Source: memory.SourceHuman, Status: memory.StatusApproved, CreatedAt: now, UpdatedAt: now,
			Version: 5, UpdatedBy: "mach"}},
		{Seq: 2, Memory: memory.Memory{ID: "m1", Deleted: true, Version: 6, BaseVersion: 5, UpdatedBy: "mach"}},
	}
}

func TestSegmentRoundTrip(t *testing.T) {
	id := newIdentity(t)
	data, err := encodeSegment(sampleOps(), id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeSegment(data, id)
	if err != nil {
		t.Fatal(err)
	}
	want := sampleOps()
	if len(got) != len(want) {
		t.Fatalf("got %d ops", len(got))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Seq != w.Seq || g.Memory.ID != w.Memory.ID || g.Memory.Version != w.Memory.Version ||
			g.Memory.Deleted != w.Memory.Deleted || !g.Memory.CreatedAt.Equal(w.Memory.CreatedAt) || g.Memory.Title != w.Memory.Title {
			t.Fatalf("op %d: got %+v want %+v", i, g, w)
		}
	}
}

func TestSegmentWrongKey(t *testing.T) {
	data, err := encodeSegment(sampleOps(), newIdentity(t).Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeSegment(data, newIdentity(t)); err == nil {
		t.Fatal("decoded with wrong key")
	}
}

func TestParseSegmentKey(t *testing.T) {
	k := SegmentKey("abc", 1, 500)
	if k != "ops/abc/00000000000000000001-00000000000000000500.jsonl.gz.age" {
		t.Fatalf("key %q", k)
	}
	m, f, l, ok := ParseSegmentKey(k)
	if !ok || m != "abc" || f != 1 || l != 500 {
		t.Fatalf("parse %q: %q %d %d %v", k, m, f, l, ok)
	}
	for _, bad := range []string{
		"ops/abc/.DS_Store",
		"ops/abc/1-500.jsonl.gz.age",
		"ops/abc/00000000000000000001-00000000000000000500.jsonl.gz",
		"ops/abc/00000000000000000500-00000000000000000001.jsonl.gz.age",
		"ops/abc/00000000000000000000-00000000000000000001.jsonl.gz.age",
		"ops//00000000000000000001-00000000000000000500.jsonl.gz.age",
		"ops/a/b/00000000000000000001-00000000000000000500.jsonl.gz.age",
		"x/abc/00000000000000000001-00000000000000000500.jsonl.gz.age",
		"ops/abc/+0000000000000000001-00000000000000000500.jsonl.gz.age",
		"ops/abc/00000000000000000001-00000000000000000500 (conflicted copy).jsonl.gz.age",
	} {
		if _, _, _, ok := ParseSegmentKey(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}
