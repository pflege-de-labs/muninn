// Package syncer exchanges age-encrypted op-log segments with a remote object store.
package syncer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"filippo.io/age"
	"github.com/pflege-de-labs/muninn/internal/remote"
	"github.com/pflege-de-labs/muninn/internal/store"
)

var ErrNoKey = errors.New("no age key: copy age.key from a machine that already syncs; run `muninn init` only on the first machine")

const foreignKeyHint = "remote has data encrypted with a different age.key; copy age.key from a machine that already syncs"

// recipientKey holds the remote's age public key in plaintext so a machine with the wrong key stops before pushing.
const recipientKey = "recipient"

type Syncer struct {
	Store    *store.Store
	Remote   remote.ObjectStore
	URL      string              // configured remote URL; a change rewinds pushed_seq
	Identity *age.X25519Identity // nil → Sync returns ErrNoKey
	LockPath string
	Batch    int // ops per segment, default 500
}

// Pulled counts rows changed by remote ops; Skipped means another process held the sync lock.
type Result struct {
	Pushed, Pulled, Conflicts int
	Skipped                   bool
}

type segment struct {
	key         string
	first, last int64
}

// begin runs the checks every sync starts with; skipped means another process holds the lock.
func (s *Syncer) begin(ctx context.Context) (unlock func(), skipped bool, err error) {
	if s.Identity == nil {
		return nil, false, ErrNoKey
	}
	f, err := TryLock(s.LockPath)
	if err != nil {
		return nil, false, fmt.Errorf("sync lock: %w", err)
	}
	if f == nil {
		return nil, true, nil
	}
	unlock = func() { _ = f.Close() }
	// Pushing under a stale id would mark the reidentified log as pushed and strand it on peers.
	if id, err := s.Store.StoredMachineID(ctx); err != nil || id != s.Store.MachineID() {
		unlock()
		return nil, false, errors.Join(err, errors.New("machine id changed (muninn reidentify); restart this process"))
	}
	if err := s.checkRecipient(ctx); err != nil {
		unlock()
		return nil, false, err
	}
	if _, err := s.Store.UseRemote(ctx, s.URL); err != nil {
		unlock()
		return nil, false, fmt.Errorf("record remote: %w", err)
	}
	return unlock, false, nil
}

// Sync applies purge markers, then pulls ops and stats, then pushes even if pulling failed, so local ops (and conflict copies just made) still go out.
func (s *Syncer) Sync(ctx context.Context) (Result, error) {
	unlock, skipped, err := s.begin(ctx)
	if err != nil {
		return Result{}, err
	}
	if skipped {
		return Result{Skipped: true}, nil
	}
	defer unlock()
	// Before the pull: a failed purge must not let purged content spread or new ops go out.
	if err := s.applyPurges(ctx); err != nil {
		return Result{}, err
	}
	var res Result
	pullErr := s.pull(ctx, &res)
	// Ops pushed under a key the remote's data was not encrypted to would be unreadable for every other machine.
	if _, ok := errors.AsType[*age.NoIdentityMatchError](pullErr); ok {
		return res, errors.Join(pullErr, errors.New("not pushing: "+foreignKeyHint))
	}
	statsErr := s.pullStats(ctx)
	pushErr := s.push(ctx, &res)
	return res, errors.Join(pullErr, statsErr, pushErr, s.pushStats(ctx))
}

// checkRecipient lets the first machine claim the remote and refuses machines whose key cannot read it.
func (s *Syncer) checkRecipient(ctx context.Context) error {
	want := s.Identity.Recipient().String()
	// List, not Get: S3 may answer Get on a missing key with 403 when ListBucket is prefix-scoped.
	keys, err := s.Remote.List(ctx, recipientKey)
	if err != nil {
		return fmt.Errorf("list remote recipient: %w", err)
	}
	if !slices.Contains(keys, recipientKey) {
		if err := s.checkReadable(ctx); err != nil {
			return err
		}
		if err := s.Remote.Put(ctx, recipientKey, []byte(want+"\n")); err != nil {
			return fmt.Errorf("claim remote: %w", err)
		}
		return nil
	}
	data, err := s.Remote.Get(ctx, recipientKey)
	if err != nil {
		return fmt.Errorf("read remote recipient: %w", err)
	}
	if got := strings.TrimSpace(string(data)); got != want {
		return fmt.Errorf("age.key does not match this remote (remote expects %s); copy age.key from a machine that already syncs", got)
	}
	return nil
}

// checkReadable allows claiming only if no segment is encrypted to another key and, if any exist, one decrypts, since recipient may lag behind ops/.
func (s *Syncer) checkReadable(ctx context.Context) error {
	keys, err := s.Remote.List(ctx, "ops/")
	if err != nil {
		return fmt.Errorf("list remote: %w", err)
	}
	readable := false
	var errs []error
	// Every segment, not one per machine: a machine whose key changed leaves a folder with mixed keys.
	for _, k := range keys {
		if _, _, _, ok := ParseSegmentKey(k); !ok {
			continue
		}
		data, err := s.Remote.Get(ctx, k)
		if err == nil {
			_, err = decodeSegment(data, s.Identity)
		}
		if _, ok := errors.AsType[*age.NoIdentityMatchError](err); ok {
			return fmt.Errorf("%s (segment %s)", foreignKeyHint, k)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("segment %s: %w", k, err))
		} else {
			readable = true
		}
	}
	if !readable && len(errs) > 0 {
		return fmt.Errorf("remote has no recipient and no readable segment: %w", errors.Join(errs...))
	}
	return nil
}

func (s *Syncer) pull(ctx context.Context, res *Result) error {
	keys, err := s.Remote.List(ctx, "ops/")
	if err != nil {
		return fmt.Errorf("list remote: %w", err)
	}
	own := s.Store.MachineID()
	byMachine := map[string][]segment{}
	for _, k := range keys {
		if m, first, last, ok := ParseSegmentKey(k); ok && m != own {
			byMachine[m] = append(byMachine[m], segment{k, first, last})
		}
	}
	var errs []error
	for _, m := range slices.Sorted(maps.Keys(byMachine)) {
		if err := s.pullMachine(ctx, m, byMachine[m], res); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// pullMachine stops at the first failing segment: applying a later one would move applied_seq past it for good.
func (s *Syncer) pullMachine(ctx context.Context, machine string, segs []segment, res *Result) error {
	slices.SortFunc(segs, func(a, b segment) int {
		return cmp.Or(cmp.Compare(a.first, b.first), cmp.Compare(a.last, b.last))
	})
	applied, err := s.Store.AppliedSeq(ctx, machine)
	if err != nil {
		return fmt.Errorf("pull machine %s: %w", machine, err)
	}
	for _, sg := range segs {
		// Checked per segment: ApplyRemote sets applied_seq outright, so an overlapped segment would rewind it.
		if sg.last <= applied {
			continue
		}
		// Op seqs are gap-free, so a hole means a segment not yet visible (e.g. folder sync still copying).
		if sg.first > applied+1 {
			return fmt.Errorf("machine %s: waiting for ops %d-%d (segment missing; folder sync incomplete?)", machine, applied+1, sg.first-1)
		}
		ops, err := s.fetch(ctx, sg)
		var r store.ApplyResult
		if err == nil {
			r, err = s.Store.ApplyRemote(ctx, machine, sg.last, ops)
		}
		if err != nil {
			return fmt.Errorf("pull machine %s segment %s: %w", machine, sg.key, err)
		}
		res.Pulled += r.Applied
		res.Conflicts += r.Conflicts
		applied = sg.last
	}
	return nil
}

// fetch rejects segments whose content disagrees with their key, since applied_seq is taken from the key.
func (s *Syncer) fetch(ctx context.Context, sg segment) ([]store.Op, error) {
	data, err := s.Remote.Get(ctx, sg.key)
	if err != nil {
		return nil, err
	}
	ops, err := decodeSegment(data, s.Identity)
	if err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if int64(len(ops)) != sg.last-sg.first+1 {
		return nil, errors.New("segment content does not match its key")
	}
	for i, o := range ops {
		if o.Seq != sg.first+int64(i) {
			return nil, errors.New("segment ops not contiguous")
		}
	}
	return ops, nil
}

// push puts before MarkPushed: a crash between them only re-pushes ops, which apply idempotently.
func (s *Syncer) push(ctx context.Context, res *Result) error {
	batch := s.Batch
	if batch <= 0 {
		batch = 500
	}
	own := s.Store.MachineID()
	for {
		ops, err := s.Store.PendingOps(ctx, batch)
		if err != nil {
			return fmt.Errorf("push: %w", err)
		}
		if len(ops) == 0 {
			return nil
		}
		if err := s.checkOwnHistory(ctx, own, ops); err != nil {
			return err
		}
		last := ops[len(ops)-1].Seq
		key := SegmentKey(own, ops[0].Seq, last)
		data, err := encodeSegment(ops, s.Identity.Recipient())
		if err != nil {
			return fmt.Errorf("push %s: %w", key, err)
		}
		if err := s.Remote.Put(ctx, key, data); err != nil {
			return fmt.Errorf("push %s: %w", key, err)
		}
		if err := s.Store.MarkPushed(ctx, last); err != nil {
			return fmt.Errorf("push %s: %w", key, err)
		}
		res.Pushed += len(ops)
	}
}

// checkOwnHistory refuses to overwrite own segments holding different ops; identical re-pushes (crash, remote switched back) pass.
func (s *Syncer) checkOwnHistory(ctx context.Context, own string, ops []store.Op) error {
	keys, err := s.Remote.List(ctx, "ops/"+own+"/")
	if err != nil {
		return fmt.Errorf("push: list own segments: %w", err)
	}
	first, last := ops[0].Seq, ops[len(ops)-1].Seq
	bySeq := make(map[int64]store.Op, len(ops))
	for _, o := range ops {
		bySeq[o.Seq] = o
	}
	for _, k := range keys {
		_, f, l, ok := ParseSegmentKey(k)
		if !ok || l < first || f > last {
			continue
		}
		// Fail closed: an unreadable own segment might hold history we would overwrite.
		remoteOps, err := s.fetch(ctx, segment{k, f, l})
		if err != nil {
			return fmt.Errorf("push: check own segment %s: %w (copy the correct age.key; if this database was copied or restored, run `muninn reidentify`)", k, err)
		}
		for _, r := range remoteOps {
			if r.Seq < first || r.Seq > last {
				continue
			}
			if o, ok := bySeq[r.Seq]; !ok || o.Memory.ID != r.Memory.ID || o.Memory.Version != r.Memory.Version {
				return fmt.Errorf("machine id %s already used by other history (database copied or restored); run `muninn reidentify`", own)
			}
		}
	}
	return nil
}
