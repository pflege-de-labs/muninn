package distill

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func msg(typ string, content any) string {
	return jsonl(map[string]any{"type": typ, "message": map[string]any{"content": content}})
}

func jsonl(e map[string]any) string {
	b, _ := json.Marshal(e)
	return string(b)
}

func blocks(b ...map[string]any) []map[string]any { return b }

func text(s string) map[string]any { return map[string]any{"type": "text", "text": s} }

func use(name string, input any) map[string]any {
	return map[string]any{"type": "tool_use", "name": name, "input": input}
}

func result(isErr bool, content any) map[string]any {
	return map[string]any{"type": "tool_result", "is_error": isErr, "content": content}
}

func extract(t *testing.T, lines ...string) (string, int, bool) {
	t.Helper()
	s, n, cut, err := Extract(strings.NewReader(strings.Join(lines, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(s) {
		t.Error("extract is not valid UTF-8")
	}
	return s, n, cut
}

func TestExtractKeepsConversation(t *testing.T) {
	s, n, cut := extract(t,
		msg("user", "first ask"),
		msg("assistant", blocks(text("first answer"), use("Read", nil))),
		msg("user", blocks(text("second ask"))),
		msg("assistant", blocks(text("second answer"), map[string]any{"type": "tool_use", "name": "Bare"})),
	)
	want := "USER: first ask\nASSISTANT: first answer\nTOOL Read: null\nUSER: second ask\nASSISTANT: second answer\nTOOL Bare: \n"
	if s != want || n != 2 || cut {
		t.Errorf("got %q %d %v", s, n, cut)
	}
}

func TestExtractShortensTools(t *testing.T) {
	long := strings.Repeat("ü", 500)
	big := "x" + strings.Repeat("é", 2560)
	s, _, _ := extract(t,
		msg("assistant", blocks(use("Bash", map[string]string{"c": long}))),
		msg("user", blocks(result(true, big))),
		msg("user", blocks(result(true, blocks(text("part one"), text("part two"))))),
		msg("user", blocks(result(false, "all fine"))),
	)
	wantInput := "TOOL Bash: " + `{"c":"` + strings.Repeat("ü", 194) + "\n"
	wantErr := "TOOL ERROR: x" + strings.Repeat("é", 1023) + "\n"
	want := wantInput + wantErr + "TOOL ERROR: part one\npart two\n"
	if s != want {
		t.Errorf("got %q", s)
	}
}

func TestExtractKeepsSaves(t *testing.T) {
	long := strings.Repeat("b", 500)
	for _, name := range []string{"memory_save", "mcp__muninn__memory_save", "mcp__muninn__memory_update"} {
		s, n, _ := extract(t, msg("assistant", blocks(use(name, map[string]string{"body": long}))))
		if s != "TOOL "+name+`: {"body":"`+long+"\"}\n" || n != 1 {
			t.Errorf("%s: got %q %d", name, s, n)
		}
	}
}

func TestExtractSkipsSidechainAndMeta(t *testing.T) {
	s, n, _ := extract(t,
		jsonl(map[string]any{"type": "user", "isMeta": true, "message": map[string]any{"content": "meta"}}),
		jsonl(map[string]any{"type": "assistant", "isSidechain": true, "message": map[string]any{"content": blocks(text("side"), use("Read", nil))}}),
		msg("system", "system"),
		msg("user", "real"),
	)
	if s != "USER: real\n" || n != 0 {
		t.Errorf("got %q %d", s, n)
	}
}

func TestExtractSkipsCompactSummary(t *testing.T) {
	s, _, _ := extract(t,
		jsonl(map[string]any{"type": "user", "isCompactSummary": true, "message": map[string]any{"content": "This session is being continued"}}),
		msg("user", "real"),
	)
	if s != "USER: real\n" {
		t.Errorf("got %q", s)
	}
}

func TestExtractSkipsCommandOutput(t *testing.T) {
	s, _, _ := extract(t,
		msg("user", "<bash-stdout>secret</bash-stdout>"),
		msg("user", blocks(text("<bash-stderr>boom</bash-stderr>"), text("<local-command-stdout>out</local-command-stdout>"))),
		msg("user", "real"),
	)
	if s != "USER: real\n" {
		t.Errorf("got %q", s)
	}
}

func TestExtractCut(t *testing.T) {
	filler := strings.Repeat("ö", 500)
	for _, count := range []int{205, 1000} {
		lines := []string{msg("assistant", blocks(text("preamble"))), msg("user", "the first prompt")}
		for range count {
			lines = append(lines, msg("assistant", blocks(text(filler))))
		}
		lines = append(lines, msg("assistant", blocks(text("the last entry"))))
		s, _, cut := extract(t, lines...)
		if !cut || len(s) > maxTotal {
			t.Errorf("%d: cut=%v len=%d", count, cut, len(s))
		}
		if !strings.HasPrefix(s, "USER: the first prompt\n"+cutMarker+"ASSISTANT: ö") || !strings.HasSuffix(s, "ASSISTANT: the last entry\n") {
			t.Errorf("%d: got %q ... %q", count, s[:100], s[len(s)-100:])
		}
	}
}

func TestExtractCutHugeEntries(t *testing.T) {
	huge := strings.Repeat("ä", maxTotal)
	s, _, cut := extract(t, msg("user", huge), msg("assistant", blocks(text(huge+"the end"))))
	if !cut || len(s) > maxTotal || !strings.HasPrefix(s, "USER: ä") || !strings.HasSuffix(s, "the end\n") {
		t.Errorf("cut=%v len=%d", cut, len(s))
	}
}

func TestExtractHugeLine(t *testing.T) {
	s, _, _ := extract(t,
		msg("user", blocks(result(false, strings.Repeat("x", 2<<20)))),
		msg("user", "after the huge line"),
	)
	if s != "USER: after the huge line\n" {
		t.Errorf("got %q", s)
	}
}

func TestExtractBadLines(t *testing.T) {
	s, _, _ := extract(t, "not json", "", msg("user", "ok"), `{"type":"user","mess`)
	if s != "USER: ok\n" {
		t.Errorf("got %q", s)
	}
}
