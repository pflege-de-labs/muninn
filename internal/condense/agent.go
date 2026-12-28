package condense

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pflege-de-labs/muninn/internal/memory"
)

// var so tests can shorten it.
var agentTimeout = 5 * time.Minute

const (
	maxStdout     = 1 << 20
	maxStderr     = 64 << 10
	maxReasonRune = 200
)

// capWriter keeps the first max bytes and drops the rest so a runaway agent cannot exhaust memory.
type capWriter struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	n := len(p) // report full length, a short write would fail io.Copy
	if room := w.max - w.buf.Len(); n > room {
		w.overflow = true
		p = p[:room]
	}
	w.buf.Write(p)
	return n, nil
}

type Merge struct {
	Replaces      []string `json:"replaces"`
	Title         string   `json:"title"`
	Body          string   `json:"body"`
	Applicability string   `json:"applicability"`
	Kind          string   `json:"kind"`
	Tags          []string `json:"tags"`
}

type Archive struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type Proposal struct {
	Merge   []Merge   `json:"merge"`
	Archive []Archive `json:"archive"`
}

type agentMemory struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Body          string    `json:"body"`
	Applicability string    `json:"applicability"`
	Kind          string    `json:"kind"`
	Tags          []string  `json:"tags"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Ask pipes the prompt and cluster to the agent command and parses its JSON answer.
func Ask(ctx context.Context, command string, cluster []memory.Memory) (Proposal, error) {
	in := make([]agentMemory, len(cluster))
	for i, m := range cluster {
		in[i] = agentMemory{m.ID, m.Title, m.Body, m.Applicability, string(m.Kind), m.Tags, m.CreatedAt, m.UpdatedAt}
	}
	js, err := json.Marshal(in)
	if err != nil {
		return Proposal{}, err
	}
	var p Proposal
	if err := Call(ctx, command, prompt+string(js), &p); err != nil {
		return Proposal{}, err
	}
	return p, nil
}

// Call pipes input to the agent command and strictly decodes the JSON object in its answer into v.
func Call(ctx context.Context, command, input string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	// #nosec G204 -- running the user's configured condense-agent is the feature
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Stdin = strings.NewReader(input)
	// keep the agent out of the user's project setup and muninn's own hooks and MCP server
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), "MUNINN_CONDENSE_AGENT=1")
	// own process group so the timeout also kills children the shell forked
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	stdout, stderr := &capWriter{max: maxStdout}, &capWriter{max: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		msg := stderr.buf.Bytes()
		if len(msg) > 500 {
			msg = msg[:500]
		}
		// the excerpt goes to the terminal, so agent output must not carry escape sequences
		clean := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, string(msg))
		return fmt.Errorf("condense-agent: %w: %s", err, strings.TrimSpace(clean))
	}
	if stdout.overflow {
		return fmt.Errorf("condense-agent: answer exceeds %d bytes", maxStdout)
	}
	out := stdout.buf.Bytes()
	start, end := bytes.IndexByte(out, '{'), bytes.LastIndexByte(out, '}')
	if start < 0 || end < start {
		return errors.New("condense-agent: no JSON object in answer")
	}
	dec := json.NewDecoder(bytes.NewReader(out[start : end+1]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("condense-agent: bad answer: %w", err)
	}
	return nil
}

// Check rejects any proposal that is not safe to store as candidates.
func Check(p Proposal, cluster []memory.Memory) error {
	known := map[string]bool{}
	for _, m := range cluster {
		known[m.ID] = true
	}
	used := map[string]bool{}
	use := func(id string) error {
		if !known[id] {
			return fmt.Errorf("id %q is not in the cluster", id)
		}
		if used[id] {
			return fmt.Errorf("id %q is used twice", id)
		}
		used[id] = true
		return nil
	}
	for i, m := range p.Merge {
		if len(m.Replaces) < 2 {
			return fmt.Errorf("merge %d: needs at least 2 ids", i)
		}
		for _, id := range m.Replaces {
			if err := use(id); err != nil {
				return fmt.Errorf("merge %d: %w", i, err)
			}
		}
		kind, err := memory.ParseKind(m.Kind)
		if err != nil {
			return fmt.Errorf("merge %d: %w", i, err)
		}
		syn := memory.Memory{Title: m.Title, Body: m.Body, Applicability: m.Applicability, Kind: kind, Tags: m.Tags}
		if err := syn.Validate(); err != nil {
			return fmt.Errorf("merge %d: %w", i, err)
		}
	}
	for i, a := range p.Archive {
		if err := use(a.ID); err != nil {
			return fmt.Errorf("archive %d: %w", i, err)
		}
		if strings.TrimSpace(a.Reason) == "" {
			return fmt.Errorf("archive %d: reason is empty", i)
		}
		if utf8.RuneCountInString(a.Reason) > maxReasonRune {
			return fmt.Errorf("archive %d: reason is longer than %d characters", i, maxReasonRune)
		}
		// the reason is printed to the terminal and stored as the archive reason
		if strings.ContainsFunc(a.Reason, unicode.IsControl) {
			return fmt.Errorf("archive %d: reason has control characters", i)
		}
	}
	return nil
}
