package store

import (
	"testing"
	"time"
)

func mkID(t *testing.T, s *Store, title string) string {
	t.Helper()
	m, err := s.Create(ctx, nm("p", title))
	if err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func sqlx(t *testing.T, s *Store, q string, args ...any) {
	t.Helper()
	if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
		t.Fatal(err)
	}
}

func TestRecallOwnMachine(t *testing.T) {
	s := open(t)
	t0 := time.Now()
	clockAt(s, t0)
	a, b := mkID(t, s, "a"), mkID(t, s, "b")
	clockAt(s, t0.Add(time.Hour))
	if err := s.Recall(ctx, a, b); err != nil {
		t.Fatal(err)
	}
	got, err := s.OwnRecalls(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	if got[a] != t0.Add(time.Hour+time.Microsecond).UnixNano() {
		t.Fatalf("at = %d", got[a])
	}
}

func TestMergeRecallsKeepsMax(t *testing.T) {
	s := open(t)
	for _, at := range []int64{10, 5} {
		if err := s.MergeRecalls(ctx, "m2", map[string]int64{"x": at}); err != nil {
			t.Fatal(err)
		}
	}
	var at int64
	if err := s.db.QueryRowContext(ctx, `SELECT at FROM recalls WHERE memory_id='x' AND machine='m2'`).Scan(&at); err != nil || at != 10 {
		t.Fatalf("%d %v", at, err)
	}
}

func TestStaleSignals(t *testing.T) {
	now := time.Now()
	old := now.Add(-400 * 24 * time.Hour)
	recent := now.Add(-time.Hour)
	cutoff := now.Add(-180 * 24 * time.Hour)
	cases := []struct {
		name  string
		setup func(s *Store, id string)
		stale bool
	}{
		{"no recall", func(*Store, string) {}, true},
		{"own recall", func(s *Store, id string) {
			sqlx(t, s, `INSERT INTO recalls VALUES (?, ?, ?)`, id, s.machine, recent.UnixNano())
		}, false},
		{"other machine recall", func(s *Store, id string) {
			sqlx(t, s, `INSERT INTO recalls VALUES (?, 'other', ?)`, id, recent.UnixNano())
		}, false},
		{"old recall", func(s *Store, id string) {
			sqlx(t, s, `INSERT INTO recalls VALUES (?, 'other', ?)`, id, old.UnixNano())
		}, true},
		{"updated recently", func(s *Store, id string) {
			sqlx(t, s, `UPDATE memories SET updated_at=? WHERE id=?`, recent.UnixNano(), id)
		}, false},
		{"keep", func(s *Store, id string) { sqlx(t, s, `UPDATE memories SET keep=1 WHERE id=?`, id) }, false},
		{"archived", func(s *Store, id string) { sqlx(t, s, `UPDATE memories SET status='archived' WHERE id=?`, id) }, false},
		{"conflict copy", func(s *Store, id string) { sqlx(t, s, `UPDATE memories SET conflict_of='other' WHERE id=?`, id) }, false},
		{"deleted", func(s *Store, id string) { sqlx(t, s, `UPDATE memories SET deleted=1 WHERE id=?`, id) }, false},
		{"pending candidate", func(s *Store, id string) { pend(t, s, id) }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := open(t)
			id := mkID(t, s, "m")
			sqlx(t, s, `UPDATE memories SET updated_at=?`, old.UnixNano())
			sqlx(t, s, `UPDATE meta SET value=? WHERE key='recall_since'`, old.UnixNano())
			c.setup(s, id)
			got, err := s.Stale(ctx, cutoff)
			if err != nil {
				t.Fatal(err)
			}
			if (len(got) == 1) != c.stale {
				t.Fatalf("stale = %v, want %v", got, c.stale)
			}
		})
	}
}

// pend makes id a replaced memory of a pending candidate; the other replaced memory is fresh.
func pend(t *testing.T, s *Store, id string) {
	t.Helper()
	if _, err := s.CreateCandidate(ctx, nm("p", "syn"), []string{id, mkID(t, s, "other")}); err != nil {
		t.Fatal(err)
	}
}

func TestStaleColdStart(t *testing.T) {
	s := open(t)
	now := time.Now()
	mkID(t, s, "m")
	sqlx(t, s, `UPDATE memories SET updated_at=?`, now.Add(-365*24*time.Hour).UnixNano())
	sqlx(t, s, `UPDATE meta SET value=? WHERE key='recall_since'`, now.UnixNano())
	got, err := s.Stale(ctx, now.Add(-180*24*time.Hour))
	if err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestLastSeen(t *testing.T) {
	s := open(t)
	id := mkID(t, s, "m")
	base := time.Now().Add(-1000 * time.Hour)
	set := func(upd, since, rec time.Duration) {
		sqlx(t, s, `UPDATE memories SET updated_at=?`, base.Add(upd).UnixNano())
		sqlx(t, s, `UPDATE meta SET value=? WHERE key='recall_since'`, base.Add(since).UnixNano())
		sqlx(t, s, `DELETE FROM recalls`)
		sqlx(t, s, `INSERT INTO recalls VALUES (?, 'o', ?)`, id, base.Add(rec).UnixNano())
	}
	for i, c := range []struct{ upd, since, rec, want time.Duration }{
		{3, 1, 2, 3}, {1, 3, 2, 3}, {1, 2, 3, 3},
	} {
		set(c.upd*time.Hour, c.since*time.Hour, c.rec*time.Hour)
		got, err := s.LastSeen(ctx, id)
		if err != nil || !got.Equal(base.Add(c.want*time.Hour)) {
			t.Fatalf("%d: %v %v", i, got, err)
		}
	}
}
