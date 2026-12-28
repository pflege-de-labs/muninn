// Package distill turns agent session transcripts into memory drafts.
package distill

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	maxInputRunes = 200
	maxErrorBytes = 2 << 10
	maxTotal      = 200 << 10
	cutMarker     = "[... middle of the session cut ...]\n"
)

type entry struct {
	Type      string `json:"type"`
	IsMeta    bool   `json:"isMeta"`
	Sidechain bool   `json:"isSidechain"`
	Compact   bool   `json:"isCompactSummary"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type block struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	IsError bool            `json:"is_error"`
	Content json.RawMessage `json:"content"`
}

type extractor struct {
	b                      strings.Builder
	toolCalls              int
	promptStart, promptEnd int
}

// Extract reduces a Claude Code JSONL transcript to the text the distill agent reads.
func Extract(r io.Reader) (text string, toolCalls int, cut bool, err error) {
	var x extractor
	br := bufio.NewReader(r)
	for {
		line, rerr := br.ReadBytes('\n')
		var e entry
		// skip odd lines, so a partial last write never loses the session
		if json.Unmarshal(line, &e) == nil {
			x.add(e)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", 0, false, rerr
		}
	}
	text, cut = x.cut()
	return text, x.toolCalls, cut, nil
}

func (x *extractor) add(e entry) {
	if e.IsMeta || e.Compact || e.Sidechain || (e.Type != "user" && e.Type != "assistant") {
		return
	}
	label := strings.ToUpper(e.Type)
	for _, b := range blocksOf(e.Message.Content) {
		switch {
		case b.Type == "text":
			if e.Type == "user" && isCommandOutput(b.Text) {
				continue
			}
			start := x.b.Len()
			x.line(label, b.Text)
			if e.Type == "user" && x.promptEnd == 0 {
				x.promptStart, x.promptEnd = start, x.b.Len()
			}
		case b.Type == "tool_use":
			x.toolCalls++
			x.line("TOOL "+b.Name, input(b))
		case b.Type == "tool_result" && b.IsError:
			var parts []string
			for _, p := range blocksOf(b.Content) {
				if p.Type == "text" {
					parts = append(parts, p.Text)
				}
			}
			x.line("TOOL ERROR", head(strings.Join(parts, "\n"), maxErrorBytes))
		}
	}
}

// isCommandOutput spots !command output, which is as uncapped and sensitive as a tool result.
func isCommandOutput(s string) bool {
	for _, p := range []string{"<bash-stdout>", "<bash-stderr>", "<local-command-stdout>"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func (x *extractor) line(label, s string) {
	x.b.WriteString(label + ": " + s + "\n")
}

// blocksOf treats plain-string content as one text block.
func blocksOf(content json.RawMessage) []block {
	var s string
	if json.Unmarshal(content, &s) == nil && s != "" {
		return []block{{Type: "text", Text: s}}
	}
	var bs []block
	_ = json.Unmarshal(content, &bs) // any other shape has nothing to keep
	return bs
}

// input keeps saved lessons whole, so the agent does not propose them again.
func input(b block) string {
	var c bytes.Buffer
	if json.Compact(&c, b.Input) != nil {
		return ""
	}
	if isSaveTool(b.Name) {
		return c.String()
	}
	n := 0
	for i := range c.String() {
		if n == maxInputRunes {
			return c.String()[:i]
		}
		n++
	}
	return c.String()
}

func isSaveTool(n string) bool {
	for _, s := range []string{"memory_save", "memory_update"} {
		if n == s || strings.HasSuffix(n, "__"+s) {
			return true
		}
	}
	return false
}

// head returns at most n bytes of s without splitting a rune.
func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// cut keeps the first user prompt and the newest text within maxTotal.
func (x *extractor) cut() (string, bool) {
	s := x.b.String()
	if len(s) <= maxTotal {
		return s, false
	}
	first := s[x.promptStart:x.promptEnd]
	// shortcut: a first prompt over half the budget is shortened, raise maxTotal if agents miss the task
	if len(first) > maxTotal/2 {
		first = head(first, maxTotal/2-1) + "\n"
	}
	first += cutMarker
	start := max(len(s)-(maxTotal-len(first)), x.promptEnd)
	if i := strings.IndexByte(s[start-1:], '\n'); i >= 0 && start+i < len(s) {
		start += i
	}
	// only a last line longer than the budget reaches this mid-rune
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return first + s[start:], true
}
