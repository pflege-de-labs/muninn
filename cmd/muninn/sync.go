package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
	"github.com/pflege-de-labs/muninn/internal/remote"
	"github.com/pflege-de-labs/muninn/internal/store"
	"github.com/pflege-de-labs/muninn/internal/syncer"
)

type SyncCmd struct{}

// loadIdentity returns nil, nil for a missing key so the syncer reports ErrNoKey.
func loadIdentity(path string) (*age.X25519Identity, error) {
	f, err := os.Open(path) // #nosec G304 -- path is the user's own age key location
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return age.ParseX25519Identity(line)
	}
	return nil, fmt.Errorf("%s: no identity found", path)
}

func (g *Globals) newSyncer(r *rt, st *store.Store) (*syncer.Syncer, error) {
	rem, err := remote.Open(r.ctx, g.Remote, g.S3)
	if err != nil {
		return nil, err
	}
	id, err := loadIdentity(g.KeyFile)
	if err != nil {
		return nil, err
	}
	return &syncer.Syncer{Store: st, Remote: rem, URL: g.Remote, Identity: id, LockPath: filepath.Join(g.DataDir, "sync.lock")}, nil
}

func (SyncCmd) Run(g *Globals, r *rt) error {
	if g.Remote == "" {
		fmt.Fprintln(r.out, "no remote configured")
		return nil
	}
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	sy, err := g.newSyncer(r, st)
	if err != nil {
		return err
	}
	res, err := sy.Sync(r.ctx)
	if res.Skipped {
		fmt.Fprintln(r.out, "sync skipped: another sync is running")
		return nil
	}
	// Counts first: a failed pull still pushes, and the user should see that.
	fmt.Fprintf(r.out, "pushed %d, pulled %d, conflicts %d\n", res.Pushed, res.Pulled, res.Conflicts)
	return err
}

type ReidentifyCmd struct{}

func (ReidentifyCmd) Run(g *Globals, r *rt) error {
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()
	// Under the sync lock: a push finishing after the reset would mark the new log as pushed.
	f, err := syncer.TryLock(filepath.Join(g.DataDir, "sync.lock"))
	if err != nil {
		return err
	}
	if f == nil {
		return errors.New("a sync is running; retry when it is done")
	}
	defer f.Close()
	old := st.MachineID()
	if err := st.Reidentify(r.ctx); err != nil {
		return err
	}
	fmt.Fprintf(r.out, "machine id %s -> %s\nrestart running `muninn mcp` processes; the next sync pushes all memories again\n", old, st.MachineID())
	return nil
}
