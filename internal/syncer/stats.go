package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"filippo.io/age"
)

const (
	statsPrefix = "stats/"
	statsSuffix = ".json.age"
)

func StatsKey(machine string) string { return statsPrefix + machine + statsSuffix }

// ParseStatsKey rejects nested paths so a stray file cannot masquerade as a machine.
func ParseStatsKey(key string) (machine string, ok bool) {
	rest, ok := strings.CutPrefix(key, statsPrefix)
	if !ok {
		return "", false
	}
	machine, ok = strings.CutSuffix(rest, statsSuffix)
	if !ok || machine == "" || strings.Contains(machine, "/") {
		return "", false
	}
	return machine, true
}

type stats struct{ Recalls map[string]int64 }

func encodeStats(st stats, r age.Recipient) ([]byte, error) {
	var buf bytes.Buffer
	aw, err := age.Encrypt(&buf, r)
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(aw).Encode(st); err != nil {
		return nil, err
	}
	if err := aw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decodeStats(data []byte, id age.Identity) (stats, error) {
	var st stats
	ar, err := age.Decrypt(bytes.NewReader(data), id)
	if err != nil {
		return st, err
	}
	b, err := io.ReadAll(ar)
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(b, &st)
}

// pushStats skips the upload unless a recall was added or refreshed, since stats are rewritten whole.
func (s *Syncer) pushStats(ctx context.Context) error {
	own, err := s.Store.OwnRecalls(ctx)
	if err != nil {
		return fmt.Errorf("push stats: %w", err)
	}
	var maxAt int64
	for _, at := range own {
		maxAt = max(maxAt, at)
	}
	// shortcut: count and newest recall miss a change that keeps both, replace with a hash if pushes go missing
	sig := strconv.Itoa(len(own)) + ":" + strconv.FormatInt(maxAt, 10)
	last, err := s.Store.StatsPushed(ctx)
	if err != nil {
		return fmt.Errorf("push stats: %w", err)
	}
	if sig == last {
		return nil
	}
	data, err := encodeStats(stats{Recalls: own}, s.Identity.Recipient())
	if err == nil {
		err = s.Remote.Put(ctx, StatsKey(s.Store.MachineID()), data)
	}
	if err != nil {
		return fmt.Errorf("push stats: %w", err)
	}
	if err := s.Store.MarkStatsPushed(ctx, sig); err != nil {
		return fmt.Errorf("push stats: %w", err)
	}
	return nil
}

// pullStats continues past a bad object so one broken peer file does not hide the others.
func (s *Syncer) pullStats(ctx context.Context) error {
	keys, err := s.Remote.List(ctx, statsPrefix)
	if err != nil {
		return fmt.Errorf("list stats: %w", err)
	}
	own := s.Store.MachineID()
	var errs []error
	for _, k := range slices.Sorted(slices.Values(keys)) {
		m, ok := ParseStatsKey(k)
		if !ok || m == own {
			continue
		}
		data, err := s.Remote.Get(ctx, k)
		var st stats
		if err == nil {
			st, err = decodeStats(data, s.Identity)
		}
		if err == nil {
			err = s.Store.MergeRecalls(ctx, m, st.Recalls)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("pull stats %s: %w", k, err))
		}
	}
	return errors.Join(errs...)
}
