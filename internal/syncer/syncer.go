// Package syncer exchanges age-encrypted op-log segments with a remote object store.
package syncer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"filippo.io/age"
	"github.com/pflege-de-labs/muninn/internal/remote"
	"github.com/pflege-de-labs/muninn/internal/store"
)

var ErrNoKey = errors.New("no age key: copy age.key from another machine or run `muninn init`")

type Syncer struct {
	Store    *store.Store
	Remote   remote.ObjectStore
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

// Sync pulls, then pushes even if pulling failed, so local ops (and conflict copies just made) still go out.
func (s *Syncer) Sync(ctx context.Context) (Result, error) {
	if s.Identity == nil {
		return Result{}, ErrNoKey
	}
	f, err := tryLock(s.LockPath)
	if err != nil {
		return Result{}, fmt.Errorf("sync lock: %w", err)
	}
	if f == nil {
		return Result{Skipped: true}, nil
	}
	defer f.Close()
	var res Result
	pullErr := s.pull(ctx, &res)
	return res, errors.Join(pullErr, s.push(ctx, &res))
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
	if len(ops) == 0 || ops[0].Seq != sg.first || ops[len(ops)-1].Seq != sg.last {
		return nil, errors.New("segment content does not match its key")
	}
	for i := 1; i < len(ops); i++ {
		if ops[i].Seq <= ops[i-1].Seq {
			return nil, errors.New("segment ops out of order")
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
