package store

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

func nd(project, title string) Draft {
	return Draft{SessionID: "s1", Project: project, Title: title, Body: "body", Applicability: "when " + title,
		Kind: memory.KindGotcha, Tags: []string{"x"}}
}

func addDraft(t *testing.T, s *Store, d Draft) Draft {
	t.Helper()
	d, err := s.AddDraft(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func opCount(t *testing.T, s *Store) int {
	t.Helper()
	ops, err := s.PendingOps(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	return len(ops)
}

func TestApproveDraftCreatesMemory(t *testing.T) {
	s := open(t)
	d := addDraft(t, s, nd("p", "t"))
	if got, err := s.GetDraft(ctx, d.ID); err != nil || !reflect.DeepEqual(got, d) || got.State != DraftPending {
		t.Fatalf("GetDraft = %+v, %v; want %+v", got, err, d)
	}
	m, err := s.ApproveDraft(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Project != "p" || got.Title != "t" || got.Body != "body" || got.Applicability != "when t" ||
		got.Kind != memory.KindGotcha || !slices.Equal(got.Tags, []string{"x"}) ||
		got.Status != memory.StatusApproved || got.Source != memory.SourceDistilled {
		t.Fatalf("memory = %+v", got)
	}
	if n := opCount(t, s); n != 1 {
		t.Fatalf("ops = %d, want 1", n)
	}
	if _, err := s.GetDraft(ctx, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetDraft after approve = %v", err)
	}
}

func TestApproveDraftTwice(t *testing.T) {
	s := open(t)
	d := addDraft(t, s, nd("p", "t"))
	if _, err := s.ApproveDraft(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApproveDraft(ctx, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second approve = %v", err)
	}
	if ms, err := s.List(ctx, ListFilter{}); err != nil || len(ms) != 1 {
		t.Fatalf("memories = %d, %v", len(ms), err)
	}
}

func TestRejectDraftDropsBody(t *testing.T) {
	s := open(t)
	d := addDraft(t, s, nd("p", "t"))
	if err := s.RejectDraft(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	ds, err := s.Drafts(ctx, DraftRejected)
	if err != nil || len(ds) != 1 || ds[0].Body != "" || ds[0].Title != "t" {
		t.Fatalf("rejected = %+v, %v", ds, err)
	}
	if _, err := s.ApproveDraft(ctx, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("approve rejected = %v", err)
	}
	if err := s.RejectDraft(ctx, d.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second reject = %v", err)
	}
}

func TestDraftsOldestFirst(t *testing.T) {
	s := open(t)
	a, b := addDraft(t, s, nd("p", "a")), addDraft(t, s, nd("p", "b"))
	ds, err := s.Drafts(ctx, DraftPending)
	if err != nil || len(ds) != 2 || ds[0].ID != a.ID || ds[1].ID != b.ID {
		t.Fatalf("drafts = %+v, %v", ds, err)
	}
}

func TestAddDraftValidates(t *testing.T) {
	s := open(t)
	noTitle, badKind := nd("p", ""), nd("p", "t")
	badKind.Kind = "nope"
	for _, d := range []Draft{noTitle, badKind} {
		if _, err := s.AddDraft(ctx, d); err == nil {
			t.Fatalf("accepted %+v", d)
		}
	}
	if ds, err := s.Drafts(ctx, DraftPending); err != nil || len(ds) != 0 {
		t.Fatalf("drafts = %+v, %v", ds, err)
	}
}

func TestKnownLessons(t *testing.T) {
	s := open(t)
	create := func(project, title string) memory.Memory {
		n := nm(project, title)
		n.Applicability = "when " + title
		m, err := s.Create(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	approved := create("p", "approved")
	create("other", "elsewhere")
	archived, conflict := create("p", "archived"), create("p", "copy")
	for q, id := range map[string]string{
		`UPDATE memories SET status='archived' WHERE id=?`:                 archived.ID,
		`UPDATE memories SET conflict_of='` + approved.ID + `' WHERE id=?`: conflict.ID,
	} {
		if _, err := s.db.ExecContext(ctx, q, id); err != nil {
			t.Fatal(err)
		}
	}
	addDraft(t, s, nd("p", "pending"))
	rejected := addDraft(t, s, nd("p", "rejected"))
	if err := s.RejectDraft(ctx, rejected.ID); err != nil {
		t.Fatal(err)
	}
	addDraft(t, s, nd("other", "foreign"))

	got, err := s.KnownLessons(ctx, []string{"p"})
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, k := range got {
		if k.Applicability != "when "+k.Title {
			t.Fatalf("applicability of %+v", k)
		}
		titles = append(titles, k.Title)
	}
	slices.Sort(titles)
	if want := []string{"approved", "pending", "rejected"}; !slices.Equal(titles, want) {
		t.Fatalf("titles = %v, want %v", titles, want)
	}
	if all, err := s.KnownLessons(ctx, nil); err != nil || len(all) != 5 {
		t.Fatalf("all = %v, %v", all, err)
	}
	if none, err := s.KnownLessons(ctx, []string{}); err != nil || len(none) != 0 {
		t.Fatalf("none = %v, %v", none, err)
	}
}

func TestDraftsNotInOpLog(t *testing.T) {
	s := open(t)
	d := addDraft(t, s, nd("p", "t"))
	if err := s.RejectDraft(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if n := opCount(t, s); n != 0 {
		t.Fatalf("ops = %d, want 0", n)
	}
}

func sessionState(t *testing.T, s *Store, id string) (state string, size int64) {
	t.Helper()
	if err := s.db.QueryRowContext(ctx, `SELECT state, distilled_size FROM sessions WHERE id=?`, id).Scan(&state, &size); err != nil {
		t.Fatal(err)
	}
	return state, size
}

func TestCommitSession(t *testing.T) {
	s := open(t)
	if err := s.RecordSession(ctx, "s1", "/x", "p", 10, true); err != nil {
		t.Fatal(err)
	}
	got, err := s.CommitSession(ctx, "s1", 0, time.Now(), 10, []Draft{nd("p", "a"), nd("", "b")})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := s.Drafts(ctx, DraftPending)
	if err != nil || !reflect.DeepEqual(got, stored) || len(got) != 2 {
		t.Fatalf("got = %+v, stored = %+v, %v", got, stored, err)
	}
	if state, size := sessionState(t, s, "s1"); state != SessionDone || size != 10 {
		t.Fatalf("state = %s %d", state, size)
	}
}

func TestCommitSessionIsAllOrNothing(t *testing.T) {
	invalid := nd("p", "boom")
	invalid.Body = ""
	for name, c := range map[string]struct {
		last    Draft
		trigger string
	}{
		"invalid draft": {last: invalid},
		"insert fails": {nd("p", "boom"), `CREATE TRIGGER t BEFORE INSERT ON drafts WHEN NEW.title='boom'
			BEGIN SELECT RAISE(ABORT, 'boom'); END`},
		"session update fails": {nd("p", "b"), `CREATE TRIGGER t BEFORE UPDATE ON sessions
			BEGIN SELECT RAISE(ABORT, 'boom'); END`},
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			if err := s.RecordSession(ctx, "s1", "/x", "p", 10, true); err != nil {
				t.Fatal(err)
			}
			if c.trigger != "" {
				if _, err := s.db.ExecContext(ctx, c.trigger); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := s.CommitSession(ctx, "s1", 0, time.Now(), 10, []Draft{nd("p", "a"), c.last}); err == nil || got != nil {
				t.Fatalf("got = %+v, %v; want error", got, err)
			}
			if ds, err := s.Drafts(ctx, DraftPending); err != nil || len(ds) != 0 {
				t.Fatalf("drafts = %+v, %v", ds, err)
			}
			if state, size := sessionState(t, s, "s1"); state != SessionPending || size != 0 {
				t.Fatalf("state = %s %d", state, size)
			}
		})
	}
}

func TestCommitSessionUnknownSession(t *testing.T) {
	s := open(t)
	if _, err := s.CommitSession(ctx, "nope", 0, time.Now(), 1, []Draft{nd("p", "a")}); !errors.Is(err, ErrSessionChanged) {
		t.Fatalf("err = %v", err)
	}
	if ds, err := s.Drafts(ctx, DraftPending); err != nil || len(ds) != 0 {
		t.Fatalf("drafts = %+v, %v", ds, err)
	}
}

func TestCommitSessionTwiceStoresOnce(t *testing.T) {
	s := open(t)
	record(t, s, "s1", "p", 10, true)
	start := time.Now()
	if _, err := s.CommitSession(ctx, "s1", 0, start, 10, []Draft{nd("p", "a")}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.CommitSession(ctx, "s1", 0, start, 10, []Draft{nd("p", "b")}); !errors.Is(err, ErrSessionChanged) || got != nil {
		t.Fatalf("second commit = %+v, %v", got, err)
	}
	if ds, err := s.Drafts(ctx, DraftPending); err != nil || len(ds) != 1 {
		t.Fatalf("drafts = %+v, %v", ds, err)
	}
}

func TestCommitSessionGrownStaysPending(t *testing.T) {
	s := open(t)
	start := time.Now()
	clockAt(s, start.Add(time.Second)) // the hook records after reading started
	record(t, s, "s1", "p", 20, false)
	if _, err := s.CommitSession(ctx, "s1", 0, start, 10, []Draft{nd("p", "a")}); err != nil {
		t.Fatal(err)
	}
	if state, size := sessionState(t, s, "s1"); state != SessionPending || size != 10 {
		t.Fatalf("state = %s %d", state, size)
	}
}
