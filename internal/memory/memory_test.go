package memory

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func validMemory() Memory {
	return Memory{
		Title:         "Use -count=1 to bypass test cache",
		Body:          "go test caches results; pass -count=1 when a test depends on env.",
		Applicability: "Go projects running integration tests",
		Kind:          KindGotcha,
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Memory)
		wantErr string
	}{
		{name: "valid", mutate: func(m *Memory) {}},
		{name: "empty title", mutate: func(m *Memory) { m.Title = "" }, wantErr: "title"},
		{name: "title 201 runes", mutate: func(m *Memory) { m.Title = strings.Repeat("é", 201) }, wantErr: "title"},
		{name: "title 200 runes ok", mutate: func(m *Memory) { m.Title = strings.Repeat("é", 200) }},
		{name: "empty body", mutate: func(m *Memory) { m.Body = "" }, wantErr: "body"},
		{name: "body 16385 bytes", mutate: func(m *Memory) { m.Body = strings.Repeat("a", 16385) }, wantErr: "body"},
		{name: "empty applicability", mutate: func(m *Memory) { m.Applicability = "" }, wantErr: "applicability"},
		{name: "bogus kind", mutate: func(m *Memory) { m.Kind = "bogus" }, wantErr: "kind"},
		{name: "deleted skips checks", mutate: func(m *Memory) {
			*m = Memory{Deleted: true}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := validMemory()
			tt.mutate(&m)
			err := m.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate() = nil, want error mentioning %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Validate() = %q, want it to mention %q", err, tt.wantErr)
			}
		})
	}
}

func TestParseKind(t *testing.T) {
	for _, s := range []string{"workflow", "correction", "debugging_pattern", "gotcha", "convention"} {
		k, err := ParseKind(s)
		if err != nil {
			t.Fatalf("ParseKind(%q) error: %v", s, err)
		}
		if string(k) != s {
			t.Fatalf("ParseKind(%q) = %q", s, k)
		}
	}

	_, err := ParseKind("Workflow")
	if err == nil {
		t.Fatal("ParseKind(\"Workflow\") = nil error, want error")
	}
	for _, s := range []string{"workflow", "correction", "debugging_pattern", "gotcha", "convention"} {
		if !strings.Contains(err.Error(), s) {
			t.Fatalf("error %q does not list valid kind %q", err, s)
		}
	}
}

func TestPurgedPlaceholder(t *testing.T) {
	now := time.Now().UTC()
	m := Memory{ID: "i", Project: "p", Title: "t", Body: "b", Applicability: "a", Kind: KindGotcha, Tags: []string{"x"},
		Source: SourceHuman, Status: StatusConflict, ConflictOf: "c", CreatedAt: now, UpdatedAt: now.Add(1),
		Version: 7, BaseVersion: 3, UpdatedBy: "m"}
	p := m.Purged()
	if p.ID != m.ID || p.ConflictOf != m.ConflictOf || p.Status != m.Status || !p.CreatedAt.Equal(m.CreatedAt) ||
		!p.UpdatedAt.Equal(m.UpdatedAt) || p.Version != m.Version || p.BaseVersion != m.BaseVersion || p.UpdatedBy != m.UpdatedBy {
		t.Fatalf("kept fields differ: %+v", p)
	}
	if !p.Deleted || p.Title != "" || p.Body != "" || p.Project != "" || p.Applicability != "" || p.Kind != "" || p.Source != "" || p.Tags != nil {
		t.Fatalf("content not emptied: %+v", p)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestArchivedJSONOmitsEmpty(t *testing.T) {
	b, err := json.Marshal(Memory{ID: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "ArchiveReason") || strings.Contains(string(b), "Keep") {
		t.Fatalf("empty fields leaked: %s", b)
	}
}

func TestOKFTags(t *testing.T) {
	got := OKFTags([]string{"go", "okf:a/b/c", "okf:x/y/z"})
	if !slices.Equal(got, []string{"okf:a/b/c", "okf:x/y/z"}) {
		t.Fatal(got)
	}
}

func TestHasOKFTag(t *testing.T) {
	// GitHub owner and repo names are case-insensitive
	if !HasOKFTag([]string{"okf:Pflege-DE/Brain/c"}, "pflege-de/brain") || !HasOKFTag([]string{"okf:o/r/c"}, "O/R") {
		t.Error("repo match must ignore case")
	}
	tags := []string{"okf:pflege-de/brain-old/x"}
	if !HasOKFTag(tags, "") || HasOKFTag(tags, "pflege-de/brain") || !HasOKFTag(tags, "pflege-de/brain-old") {
		t.Fatal("repo match must be exact on owner/repo")
	}
	if HasOKFTag([]string{"go"}, "") {
		t.Fatal("no okf tag")
	}
}
