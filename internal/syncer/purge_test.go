package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/google/uuid"
	"github.com/pflege-de-labs/muninn/internal/remote"
	"github.com/pflege-de-labs/muninn/internal/store"
)

const secret = "zqxsecretvalue"

func remoteText(t *testing.T, s *Syncer) string {
	t.Helper()
	keys, err := s.Remote.List(ctx, "ops/")
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	for _, k := range keys {
		if _, _, _, ok := ParseSegmentKey(k); !ok {
			continue
		}
		data, err := s.Remote.Get(ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		ops, err := decodeSegment(data, s.Identity)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(ops)
		sb.Write(b)
	}
	return sb.String()
}

func putMarker(t *testing.T, s *Syncer, ids ...string) string {
	t.Helper()
	data, err := encodeMarker(ids, s.Identity.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	key := PurgeKey(uuid.NewString())
	if err := s.Remote.Put(ctx, key, data); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestPurgeKeyParse(t *testing.T) {
	u := uuid.NewString()
	if !ParsePurgeKey(PurgeKey(u)) {
		t.Error("valid key rejected")
	}
	for _, k := range []string{"purges/x.json.age", "purges/" + u + ".json", "ops/" + u + ".json.age", "", "p", strings.ToUpper(PurgeKey(u))} {
		if ParsePurgeKey(k) {
			t.Errorf("accepted %q", k)
		}
	}
}

func TestMarkerRoundTrip(t *testing.T) {
	id := newIdentity(t)
	data, err := encodeMarker([]string{"a", "b"}, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeMarker(data, id)
	if err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	_, err = decodeMarker(data, newIdentity(t))
	if _, ok := errors.AsType[*age.NoIdentityMatchError](err); !ok {
		t.Fatalf("want NoIdentityMatchError, got %v", err)
	}
}

func TestSyncAppliesPurgeMarker(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	m := create(t, a, secret)
	sync(t, sa)
	sync(t, sb)
	key := putMarker(t, sb, m.ID)
	sync(t, sb)
	if _, err := b.Get(ctx, m.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("B Get err %v", err)
	}
	if done, err := b.PurgeDone(ctx, key); err != nil || !done {
		t.Fatalf("PurgeDone %v %v", done, err)
	}
	sync(t, sa)
	if strings.Contains(remoteText(t, sa), secret) {
		t.Fatal("secret still on remote")
	}
	if _, err := a.Get(ctx, m.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("A Get err %v", err)
	}
}

func TestSyncSkipsUnrewrittenSegment(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	c, sc := newMachine(t, rd, id)
	m := create(t, a, secret)
	sync(t, sa)
	putMarker(t, sa, m.ID)
	sync(t, sc)
	if got := titles(t, c); len(got) != 0 {
		t.Fatalf("C has %v", got)
	}
	if got := applied(t, c, a.MachineID()); got != 1 {
		t.Fatalf("applied %d", got)
	}
}

func TestUnreadableMarkerStopsSync(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	b, sb := newMachine(t, rd, id)
	create(t, b, "local")
	if err := sb.Remote.Put(ctx, PurgeKey(uuid.NewString()), []byte("garbage")); err != nil {
		t.Fatal(err)
	}
	res, err := sb.Sync(ctx)
	if err == nil || res.Pushed != 0 || res.Pulled != 0 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if strings.Contains(remoteText(t, sb), "local") {
		t.Fatal("pushed despite failed purge")
	}
}

func TestPurgeCoversConflictCopies(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	_, sc := newMachine(t, rd, id)
	m := create(t, a, "base")
	sync(t, sa)
	sync(t, sb)
	edit(t, a, m.ID, secret+" a")
	edit(t, b, m.ID, secret+" b")
	sync(t, sa)
	sync(t, sb)
	sync(t, sa)
	if !strings.Contains(remoteText(t, sa), `"ConflictOf":"`+m.ID) {
		t.Fatal("setup: no conflict copy on remote")
	}
	putMarker(t, sa, m.ID)
	sync(t, sa)
	sync(t, sb)
	sync(t, sc)
	if txt := remoteText(t, sa); strings.Contains(txt, secret) {
		t.Fatalf("secret on remote: %s", txt)
	}
	d, sd := newMachine(t, rd, id)
	sync(t, sd)
	if got := state(t, d); len(got) != 0 {
		t.Fatalf("D state %v", got)
	}
}

func TestPurgeThenRemoteSwitch(t *testing.T) {
	rd1, rd2, id := t.TempDir(), t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd1, id)
	m := create(t, a, secret)
	sync(t, sa)
	putMarker(t, sa, m.ID)
	sync(t, sa)
	useRemote(t, sa, rd2)
	sync(t, sa)
	if strings.Contains(remoteText(t, sa), secret) {
		t.Fatal("secret on new remote")
	}
}

type failPut struct {
	remote.ObjectStore
	key string
}

func (f failPut) Put(ctx context.Context, key string, data []byte) error {
	if key == f.key {
		return errors.New("put refused")
	}
	return f.ObjectStore.Put(ctx, key, data)
}

func TestPurgeRewritesRetiredMachine(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	m := create(t, a, secret)
	sync(t, sa)
	sync(t, sb)
	res, err := sb.Purge(ctx, []string{m.ID})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rewritten != 1 || res.Scanned < 1 || res.Skipped {
		t.Fatalf("result %+v", res)
	}
	if strings.Contains(remoteText(t, sb), secret) {
		t.Fatal("secret still on remote")
	}
	if _, err := b.Get(ctx, m.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("B Get err %v", err)
	}
	keys, _ := sb.Remote.List(ctx, purgePrefix)
	if len(keys) != 1 {
		t.Fatalf("markers %v", keys)
	}
	if done, err := b.PurgeDone(ctx, keys[0]); err != nil || !done {
		t.Fatalf("PurgeDone %v %v", done, err)
	}
}

func TestPurgeRerunAfterFailure(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	m := create(t, a, secret)
	sync(t, sa)
	sync(t, sb)
	good := sb.Remote
	aKeys, _ := good.List(ctx, "ops/"+a.MachineID()+"/")
	sb.Remote = failPut{good, aKeys[0]}
	if _, err := sb.Purge(ctx, []string{m.ID}); err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(remoteText(t, sb), secret) {
		t.Fatal("secret should remain")
	}
	keys, _ := good.List(ctx, purgePrefix)
	if done, err := b.PurgeDone(ctx, keys[0]); err != nil || done {
		t.Fatalf("PurgeDone %v %v", done, err)
	}
	sb.Remote = good
	if _, err := sb.Purge(ctx, []string{m.ID}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(remoteText(t, sb), secret) {
		t.Fatal("secret still on remote")
	}
}

func TestPurgeSkippedWhenLocked(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	m := create(t, a, secret)
	sync(t, sa)
	sync(t, sb)
	f, err := TryLock(sb.LockPath)
	if err != nil || f == nil {
		t.Fatalf("lock %v %v", f, err)
	}
	defer f.Close()
	res, err := sb.Purge(ctx, []string{m.ID})
	if err != nil || !res.Skipped {
		t.Fatalf("res %+v err %v", res, err)
	}
	if _, err := b.Get(ctx, m.ID); err != nil {
		t.Fatalf("row gone: %v", err)
	}
}

func TestPeerPendingEditAfterPurge(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	m := create(t, a, "plain")
	sync(t, sa)
	sync(t, sb)
	edit(t, b, m.ID, secret)
	if _, err := sa.Purge(ctx, []string{m.ID}); err != nil {
		t.Fatal(err)
	}
	sync(t, sb)
	if strings.Contains(remoteText(t, sa), secret) {
		t.Fatal("secret on remote")
	}
}

func TestPurgeRejectsBadIDsWithoutMarker(t *testing.T) {
	_, sa := newMachine(t, t.TempDir(), newIdentity(t))
	for _, ids := range [][]string{nil, {""}} {
		if _, err := sa.Purge(ctx, ids); err == nil {
			t.Fatalf("ids %q: want error", ids)
		}
		if keys, _ := sa.Remote.List(ctx, purgePrefix); len(keys) != 0 {
			t.Fatalf("marker written: %v", keys)
		}
	}
}

type racePut struct {
	remote.ObjectStore
	t   *testing.T
	s   *Syncer
	hit bool
}

func (r *racePut) Put(ctx context.Context, key string, data []byte) error {
	if _, _, _, ok := ParseSegmentKey(key); ok && !r.hit {
		r.hit = true
		putMarker(r.t, r.s, "other-id")
	}
	return r.ObjectStore.Put(ctx, key, data)
}

func TestPurgeDetectsConcurrentPurge(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	m := create(t, a, secret)
	sync(t, sa)
	sa.Remote = &racePut{ObjectStore: sa.Remote, t: t, s: sa}
	_, err := sa.Purge(ctx, []string{m.ID})
	if err == nil || !strings.Contains(err.Error(), "concurrent purge detected") {
		t.Fatalf("err %v", err)
	}
	keys, _ := sa.Remote.List(ctx, purgePrefix)
	for _, k := range keys {
		if done, _ := a.PurgeDone(ctx, k); done {
			t.Fatalf("marker %s marked done", k)
		}
	}
}

func TestPurgeRefusesConflictCopyWithoutMarker(t *testing.T) {
	rd, id := t.TempDir(), newIdentity(t)
	a, sa := newMachine(t, rd, id)
	b, sb := newMachine(t, rd, id)
	m := create(t, a, "base")
	sync(t, sa)
	sync(t, sb)
	edit(t, a, m.ID, "a")
	edit(t, b, m.ID, "b")
	sync(t, sa)
	sync(t, sb)
	sync(t, sa)
	cps, err := b.List(ctx, store.ListFilter{ConflictOf: m.ID})
	if err != nil || len(cps) != 1 {
		t.Fatalf("setup %v %v", cps, err)
	}
	if _, err := sb.Purge(ctx, []string{cps[0].ID}); err == nil || !strings.Contains(err.Error(), "conflict copy") {
		t.Fatalf("err %v", err)
	}
	if keys, _ := sb.Remote.List(ctx, purgePrefix); len(keys) != 0 {
		t.Fatalf("marker written: %v", keys)
	}
}
