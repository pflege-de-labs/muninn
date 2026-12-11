package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pflege-de-labs/muninn/internal/mcpserver"
	"github.com/pflege-de-labs/muninn/internal/store"
	"github.com/pflege-de-labs/muninn/internal/syncer"
)

type MCPCmd struct{}

func (MCPCmd) Run(g *Globals, r *rt) error {
	if inCondenseAgent(r) {
		return errors.New("muninn mcp is disabled inside the condense agent")
	}
	log := slog.New(slog.NewTextHandler(r.err, nil)) // stdout is the MCP channel
	st, err := g.openStore()
	if err != nil {
		return err
	}
	defer st.Close()

	sy := g.mcpSyncer(r, st, log)

	sctx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	if sy != nil {
		go func() {
			defer close(done)
			syncLoop(sctx, log, sy, g.SyncInterval)
		}()
	} else {
		close(done)
	}

	err = mcpserver.New(st, g.projectID(r), version).Run(r.ctx, &mcp.StdioTransport{})
	cancel()
	<-done
	if sy != nil {
		fctx, fcancel := context.WithTimeout(context.WithoutCancel(r.ctx), 10*time.Second)
		defer fcancel()
		syncOnce(fctx, log, sy)
	}
	return err
}

func syncLoop(ctx context.Context, log *slog.Logger, sy *syncer.Syncer, every time.Duration) {
	if every <= 0 {
		every = 5 * time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		syncOnce(ctx, log, sy)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func syncOnce(ctx context.Context, log *slog.Logger, sy *syncer.Syncer) {
	if res, err := sy.Sync(ctx); err != nil {
		log.Error("sync failed", "err", err)
	} else if !res.Skipped {
		log.Info("synced", "pushed", res.Pushed, "pulled", res.Pulled, "conflicts", res.Conflicts)
	}
}

// mcpSyncer returns nil when sync is off or unusable; sync problems must never stop tool serving.
func (g *Globals) mcpSyncer(r *rt, st *store.Store, log *slog.Logger) *syncer.Syncer {
	if g.Remote == "" {
		return nil
	}
	sy, err := g.newSyncer(r, st)
	if err != nil {
		log.Error("sync disabled", "err", err)
		return nil
	}
	if sy.Identity == nil {
		log.Error("sync disabled", "err", syncer.ErrNoKey)
		return nil
	}
	return sy
}
