package distill

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/pflege-de-labs/muninn/internal/condense"
	"github.com/pflege-de-labs/muninn/internal/memory"
	"github.com/pflege-de-labs/muninn/internal/store"
)

const (
	defaultMaxSessions = 10
	runningGuard       = 30 * time.Minute
	maxLessons         = 5
)

type Options struct {
	Agent       string
	MaxSessions int // 0 means 10
	DryRun      bool
}

type Lesson struct {
	Title         string   `json:"title"`
	Body          string   `json:"body"`
	Applicability string   `json:"applicability"`
	Kind          string   `json:"kind"`
	Tags          []string `json:"tags"`
	Global        bool     `json:"global"`
}

// Report lists what a run did; Done, Lost and Cut hold session ids.
type Report struct {
	Drafts          []store.Draft
	Done, Lost, Cut []string
	Skipped         []error
	Running         int
}

type knownLesson struct {
	Title         string `json:"title"`
	Applicability string `json:"applicability"`
}

// Run turns pending sessions into drafts, oldest first; a failed session stays pending.
func Run(ctx context.Context, st *store.Store, o Options) (Report, error) {
	var rep Report
	if o.MaxSessions <= 0 {
		o.MaxSessions = defaultMaxSessions
	}
	sessions, err := st.PendingSessions(ctx)
	if err != nil {
		return rep, err
	}
	processed := 0
	for _, s := range sessions {
		if processed == o.MaxSessions {
			break
		}
		// a resumed session keeps its old end time
		if time.Since(s.LastSeen) < runningGuard && (s.EndedAt.IsZero() || s.LastSeen.After(s.EndedAt)) {
			rep.Running++
			continue
		}
		readStart := time.Now()
		chunk, end, err := readNew(s.Path, s.DistilledSize)
		if errors.Is(err, fs.ErrNotExist) {
			processed++
			rep.Lost = append(rep.Lost, s.ID)
			if !o.DryRun {
				if err := st.MarkSessionLost(ctx, s.ID); err != nil {
					return rep, err
				}
			}
			continue
		}
		var text string
		var toolCalls int
		var cut bool
		if err == nil {
			text, toolCalls, cut, err = Extract(bytes.NewReader(chunk))
		}
		if err != nil {
			rep.Skipped = append(rep.Skipped, fmt.Errorf("session %s: %w", s.ID, err))
			continue
		}
		processed++

		var drafts []store.Draft
		if toolCalls > 0 {
			if cut {
				rep.Cut = append(rep.Cut, s.ID)
			}
			input, err := agentInput(ctx, st, s.Project, rep.Drafts, text)
			if err != nil {
				return rep, err
			}
			drafts, err = propose(ctx, o.Agent, input, s)
			if ctx.Err() != nil {
				return rep, ctx.Err()
			}
			if err != nil {
				rep.Skipped = append(rep.Skipped, fmt.Errorf("session %s: %w", s.ID, err))
				continue
			}
		}
		if !o.DryRun {
			drafts, err = st.CommitSession(ctx, s.ID, s.DistilledSize, readStart, end, drafts)
			if errors.Is(err, store.ErrSessionChanged) {
				rep.Skipped = append(rep.Skipped, fmt.Errorf("session %s: %w", s.ID, err))
				continue
			}
			if err != nil {
				return rep, err
			}
		}
		rep.Drafts = append(rep.Drafts, drafts...)
		rep.Done = append(rep.Done, s.ID)
	}
	return rep, nil
}

// readNew returns the complete lines after from, so a line still being written is not split.
func readNew(path string, from int64) ([]byte, int64, error) {
	f, err := os.Open(path) // #nosec G304 -- the local hook recorded this transcript path
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if info.Size() < from {
		from = 0 // rewritten or truncated
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return nil, 0, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, 0, err
	}
	b = b[:bytes.LastIndexByte(b, '\n')+1]
	return b, from + int64(len(b)), nil
}

// agentInput adds the unsaved drafts of a dry run to the known lessons.
func agentInput(ctx context.Context, st *store.Store, project string, run []store.Draft, text string) (string, error) {
	scopes := []string{""}
	if project != "" {
		scopes = []string{project, ""}
	}
	stored, err := st.KnownLessons(ctx, scopes)
	if err != nil {
		return "", err
	}
	known := []knownLesson{}
	for _, k := range stored {
		known = append(known, knownLesson(k))
	}
	for _, d := range run {
		// a saved draft has an id and is already in stored
		if d.ID == "" && slices.Contains(scopes, d.Project) {
			known = append(known, knownLesson{d.Title, d.Applicability})
		}
	}
	js, err := json.Marshal(known)
	if err != nil {
		return "", err
	}
	return prompt + knownMarker + string(js) + "\n" + sessionMarker + text, nil
}

// propose asks the agent and checks every lesson first, so a session is all or nothing.
func propose(ctx context.Context, command, input string, s store.Session) ([]store.Draft, error) {
	var a struct {
		Lessons []Lesson `json:"lessons"`
	}
	if err := condense.Call(ctx, command, input, &a); err != nil {
		return nil, err
	}
	// an answer like {} must not mark the session done
	if a.Lessons == nil {
		return nil, errors.New("condense-agent: answer has no lessons list")
	}
	if len(a.Lessons) > maxLessons {
		return nil, fmt.Errorf("condense-agent: %d lessons, at most %d", len(a.Lessons), maxLessons)
	}
	drafts := make([]store.Draft, len(a.Lessons))
	for i, l := range a.Lessons {
		d := store.Draft{SessionID: s.ID, Project: s.Project, Title: l.Title, Body: l.Body,
			Applicability: l.Applicability, Kind: memory.Kind(l.Kind), Tags: l.Tags}
		if l.Global {
			d.Project = ""
		}
		m := memory.Memory{Title: d.Title, Body: d.Body, Applicability: d.Applicability, Kind: d.Kind}
		if err := m.Validate(); err != nil {
			return nil, fmt.Errorf("lesson %d: %w", i+1, err)
		}
		drafts[i] = d
	}
	return drafts, nil
}
