package store

import (
	"strconv"
	"testing"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

func mk(t *testing.T, s *Store, project, title string) memory.Memory {
	t.Helper()
	m, err := s.Create(ctx, nm(project, title))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSearchAndThenOr(t *testing.T) {
	s := open(t)
	mk(t, s, "", "podman machine start")
	mk(t, s, "", "docker compose")
	if h, err := s.Search(ctx, SearchQuery{Text: "podman start"}); err != nil || len(h) != 1 {
		t.Fatalf("and: %v %v", h, err)
	}
	h, err := s.Search(ctx, SearchQuery{Text: "podman compose"})
	if err != nil || len(h) != 2 {
		t.Fatalf("or: %v %v", h, err)
	}
	if h[0].Snippet == "" {
		t.Fatal("empty snippet")
	}
}

func TestSearchScope(t *testing.T) {
	s := open(t)
	mk(t, s, "a", "shared topic")
	mk(t, s, "", "shared topic")
	h, err := s.Search(ctx, SearchQuery{Text: "topic", Projects: []string{"b", ""}})
	if err != nil || len(h) != 1 || h[0].Project != "" {
		t.Fatalf("%v %v", h, err)
	}
	if h, err := s.Search(ctx, SearchQuery{Text: "topic", Projects: []string{}}); err != nil || len(h) != 0 {
		t.Fatalf("empty projects: %v %v", h, err)
	}
	if l, err := s.List(ctx, ListFilter{Projects: []string{}}); err != nil || len(l) != 0 {
		t.Fatalf("list empty projects: %v %v", l, err)
	}
}

func TestSearchExcludesDeletedAndConflict(t *testing.T) {
	s := open(t)
	d := mk(t, s, "", "zebra one")
	c := mk(t, s, "", "zebra two")
	mk(t, s, "", "zebra three")
	if err := s.Delete(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE memories SET status='conflict' WHERE id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	h, err := s.Search(ctx, SearchQuery{Text: "zebra"})
	if err != nil || len(h) != 1 || h[0].Title != "zebra three" {
		t.Fatalf("%v %v", h, err)
	}
}

func TestSearchKind(t *testing.T) {
	s := open(t)
	mk(t, s, "", "kind probe")
	if h, _ := s.Search(ctx, SearchQuery{Text: "probe", Kind: memory.KindWorkflow}); len(h) != 0 {
		t.Fatal("kind filter ignored")
	}
	if h, _ := s.Search(ctx, SearchQuery{Text: "probe", Kind: memory.KindGotcha}); len(h) != 1 {
		t.Fatal("kind match missing")
	}
}

func TestSearchHostileQuery(t *testing.T) {
	s := open(t)
	mk(t, s, "", "über a x")
	for _, q := range []string{`"`, `a"b`, `*`, `-x`, `NEAR(a b)`, `col:x`, `(`, `über`, `""`} {
		if _, err := s.Search(ctx, SearchQuery{Text: q}); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
}

func TestSearchLimit(t *testing.T) {
	s := open(t)
	for i := range 60 {
		mk(t, s, "", "limit probe "+strconv.Itoa(i))
	}
	for _, c := range []struct{ in, want int }{{0, 5}, {100, 50}, {7, 7}} {
		h, err := s.Search(ctx, SearchQuery{Text: "probe", Limit: c.in})
		if err != nil || len(h) != c.want {
			t.Fatalf("limit %d: got %d, %v", c.in, len(h), err)
		}
	}
}

func TestFTSSyncOnUpdateDelete(t *testing.T) {
	s := open(t)
	m := mk(t, s, "", "oldtitle")
	nt := "newtitle"
	if _, err := s.Update(ctx, m.ID, Patch{Title: &nt}); err != nil {
		t.Fatal(err)
	}
	n := func(q string) int {
		h, err := s.Search(ctx, SearchQuery{Text: q})
		if err != nil {
			t.Fatal(err)
		}
		return len(h)
	}
	if n("oldtitle") != 0 || n("newtitle") != 1 {
		t.Fatal("fts not synced after update")
	}
	if err := s.Delete(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if n("newtitle") != 0 {
		t.Fatal("deleted row still matches")
	}
}
