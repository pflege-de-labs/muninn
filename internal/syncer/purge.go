package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	"filippo.io/age"
	"github.com/google/uuid"
)

const (
	purgePrefix = "purges/"
	purgeSuffix = ".json.age"
)

func PurgeKey(id string) string { return purgePrefix + id + purgeSuffix }

// ParsePurgeKey accepts only keys PurgeKey would produce from a UUID, so stray files are ignored.
func ParsePurgeKey(key string) bool {
	rest, ok := strings.CutPrefix(key, purgePrefix)
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, purgeSuffix)
	if !ok {
		return false
	}
	u, err := uuid.Parse(id)
	return err == nil && PurgeKey(u.String()) == key
}

type marker struct{ IDs []string }

func encodeMarker(ids []string, r age.Recipient) ([]byte, error) {
	var buf bytes.Buffer
	aw, err := age.Encrypt(&buf, r)
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(aw).Encode(marker{IDs: ids}); err != nil {
		return nil, err
	}
	if err := aw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeMarker(data []byte, id age.Identity) ([]string, error) {
	ar, err := age.Decrypt(bytes.NewReader(data), id)
	if err != nil {
		return nil, err
	}
	b, err := io.ReadAll(ar)
	if err != nil {
		return nil, err
	}
	var m marker
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m.IDs, nil
}

// rewrite blanks matching ops in the given own segments; one failing key does not stop the rest.
func (s *Syncer) rewrite(ctx context.Context, keys []string, ids map[string]bool) (int, error) {
	var errs []error
	rewritten := 0
	for _, k := range keys {
		_, first, last, ok := ParseSegmentKey(k)
		if !ok {
			continue
		}
		ops, err := s.fetch(ctx, segment{k, first, last})
		if err != nil {
			errs = append(errs, fmt.Errorf("rewrite %s: %w", k, err))
			continue
		}
		changed := false
		for i, o := range ops {
			if !ids[o.Memory.ID] && !ids[o.Memory.ConflictOf] {
				continue
			}
			if p := o.Memory.Purged(); !reflect.DeepEqual(p, o.Memory) {
				ops[i].Memory = p
				changed = true
			}
		}
		if !changed {
			continue
		}
		data, err := encodeSegment(ops, s.Identity.Recipient())
		if err == nil {
			err = s.Remote.Put(ctx, k, data)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("rewrite %s: %w", k, err))
			continue
		}
		rewritten++
	}
	return rewritten, errors.Join(errs...)
}

// applyPurges runs before the pull so purged content never lands locally, and retries until the rewrite succeeded.
func (s *Syncer) applyPurges(ctx context.Context) error {
	keys, err := s.Remote.List(ctx, purgePrefix)
	if err != nil {
		return fmt.Errorf("list purge markers: %w", err)
	}
	own := s.Store.MachineID()
	for _, k := range slices.Sorted(slices.Values(keys)) {
		if !ParsePurgeKey(k) {
			continue
		}
		if done, err := s.Store.PurgeDone(ctx, k); err != nil || done {
			if err != nil {
				return fmt.Errorf("purge %s: %w", k, err)
			}
			continue
		}
		data, err := s.Remote.Get(ctx, k)
		var ids []string
		if err == nil {
			ids, err = decodeMarker(data, s.Identity)
		}
		if err != nil {
			return fmt.Errorf("purge marker %s: %w", k, err)
		}
		res, err := s.Store.Purge(ctx, ids)
		if err != nil {
			return fmt.Errorf("purge %s: %w", k, err)
		}
		segs, err := s.Remote.List(ctx, "ops/"+own+"/")
		if err != nil {
			return fmt.Errorf("purge %s: list own segments: %w", k, err)
		}
		var hit []string
		for _, sk := range segs {
			if _, f, l, ok := ParseSegmentKey(sk); ok && slices.ContainsFunc(res.Seqs, func(q int64) bool { return q >= f && q <= l }) {
				hit = append(hit, sk)
			}
		}
		idSet := map[string]bool{}
		for _, id := range ids {
			idSet[id] = true
		}
		if _, err := s.rewrite(ctx, hit, idSet); err != nil {
			return fmt.Errorf("purge %s: %w", k, err)
		}
		if err := s.Store.MarkPurgeDone(ctx, k); err != nil {
			return fmt.Errorf("purge %s: %w", k, err)
		}
	}
	return nil
}

type PurgeResult struct {
	Rows, Scanned, Rewritten int
	Skipped                  bool
}

// Purge order (marker, local, remote) means a crash at any point is finished by rerunning Purge.
func (s *Syncer) Purge(ctx context.Context, ids []string) (PurgeResult, error) {
	// A bad marker on the remote would make every machine's sync fail, so validate first.
	if len(ids) == 0 || slices.Contains(ids, "") {
		return PurgeResult{}, errors.New("purge: ids must be non-empty")
	}
	if _, _, err := s.Store.PurgeTargets(ctx, ids); err != nil {
		return PurgeResult{}, err
	}
	unlock, skipped, err := s.begin(ctx)
	if err != nil {
		return PurgeResult{}, err
	}
	if skipped {
		return PurgeResult{Skipped: true}, nil
	}
	defer unlock()
	if err := s.applyPurges(ctx); err != nil {
		return PurgeResult{}, err
	}
	before, err := s.Remote.List(ctx, purgePrefix)
	if err != nil {
		return PurgeResult{}, fmt.Errorf("list purge markers: %w", err)
	}
	data, err := encodeMarker(ids, s.Identity.Recipient())
	if err != nil {
		return PurgeResult{}, err
	}
	mid, err := uuid.NewV7()
	if err != nil {
		return PurgeResult{}, err
	}
	key := PurgeKey(mid.String())
	if err := s.Remote.Put(ctx, key, data); err != nil {
		return PurgeResult{}, fmt.Errorf("put purge marker: %w", err)
	}
	local, err := s.Store.Purge(ctx, ids)
	if err != nil {
		return PurgeResult{}, err
	}
	res := PurgeResult{Rows: local.Rows}
	keys, err := s.Remote.List(ctx, "ops/")
	if err != nil {
		return res, fmt.Errorf("list segments: %w", err)
	}
	// shortcut: downloads every segment once per purge; upgrade with compaction (roadmap) when histories grow large.
	for _, k := range keys {
		if _, _, _, ok := ParseSegmentKey(k); ok {
			res.Scanned++
		}
	}
	idSet := map[string]bool{}
	for _, id := range ids {
		idSet[id] = true
	}
	res.Rewritten, err = s.rewrite(ctx, keys, idSet)
	if err != nil {
		return res, err
	}
	after, err := s.Remote.List(ctx, purgePrefix)
	if err != nil {
		return res, fmt.Errorf("list purge markers: %w", err)
	}
	// A parallel purge can rewrite a segment from stale content, so its ids may be back.
	for _, k := range after {
		if k != key && ParsePurgeKey(k) && !slices.Contains(before, k) {
			return res, errors.New("concurrent purge detected; rerun muninn purge --yes")
		}
	}
	return res, s.Store.MarkPurgeDone(ctx, key)
}
