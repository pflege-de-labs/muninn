// Command muninn is a local memory store for coding agents.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/alecthomas/kong"
	kongyaml "github.com/alecthomas/kong-yaml"
	"github.com/pflege-de-labs/muninn/internal/project"
	"github.com/pflege-de-labs/muninn/internal/remote"
	"github.com/pflege-de-labs/muninn/internal/store"
)

var version = "dev"

type Globals struct {
	Config         kong.ConfigFlag  `help:"Config file."`
	Project        string           `help:"Override project id."`
	Remote         string           `help:"s3://bucket/prefix or file:///path; empty = local only."`
	S3             remote.S3Config  `embed:"" prefix:"s3-"`
	SyncInterval   time.Duration    `default:"5m" help:"Background sync interval in mcp."`
	ArchiveAfter   time.Duration    `default:"4320h" help:"Archive memories not recalled for this long (muninn condense)."`
	CondenseAgent  string           `help:"Command for muninn condense and distill (stdin: prompt and data, stdout: JSON). Sends memories and session text wherever that command sends them."`
	TranscriptDays int              `default:"30" help:"Days until Claude Code deletes a transcript (its cleanupPeriodDays)."`
	DataDir        string           `default:"${data_dir}" hidden:""`
	KeyFile        string           `default:"${key_file}" hidden:""`
	JSON           bool             `help:"JSON output for read commands."`
	Version        kong.VersionFlag `help:"Print version."`
}

type CLI struct {
	Globals
	Init       InitCmd       `cmd:"" help:"Create config, database and age key."`
	MCP        MCPCmd        `cmd:"" name:"mcp" help:"Run the MCP server on stdio."`
	Sync       SyncCmd       `cmd:"" help:"Pull and push to the remote."`
	Search     SearchCmd     `cmd:"" help:"Search memories."`
	List       ListCmd       `cmd:"" help:"List memories."`
	Show       ShowCmd       `cmd:"" help:"Show one memory."`
	Add        AddCmd        `cmd:"" help:"Add a memory."`
	Edit       EditCmd       `cmd:"" help:"Edit a memory in $EDITOR."`
	Rm         RmCmd         `cmd:"" help:"Delete a memory."`
	Resolve    ResolveCmd    `cmd:"" help:"Accept a conflict copy as the new version."`
	Reidentify ReidentifyCmd `cmd:"" help:"Give this database a new machine id (after copying or restoring it)."`
	Purge      PurgeCmd      `cmd:"" help:"Remove a memory's content from this machine and the remote (irreversible)."`
	Condense   CondenseCmd   `cmd:"" help:"Archive memories nobody recalled for archive-after."`
	Distill    DistillCmd    `cmd:"" help:"Draft lessons from recorded agent sessions for review."`
	Review     ReviewCmd     `cmd:"" help:"List proposals from condense and distill."`
	Approve    ApproveCmd    `cmd:"" help:"Approve a proposal (merge or draft)."`
	Reject     RejectCmd     `cmd:"" help:"Reject a proposal (merge or draft)."`
	Topics     TopicsCmd     `cmd:"" help:"Rank groups of related memories to offer to an OKF bundle."`
	Restore    RestoreCmd    `cmd:"" help:"Bring back an archived memory and never archive it automatically again."`
	Hook       HookCmd       `cmd:"" help:"Agent harness hooks (read hook JSON on stdin)."`
	Man        ManCmd        `cmd:"" help:"Print the man page."`
	Completion CompletionCmd `cmd:"" help:"Print a shell completion script."`
}

// rt is what commands need from the process, injectable for tests.
type rt struct {
	ctx      context.Context
	out, err io.Writer
	in       io.Reader
	env      func(string) string
	app      *kong.Kong
}

func xdgDir(env func(string) string, xdg, fallback string) string {
	if d := env(xdg); d != "" {
		return filepath.Join(d, "muninn")
	}
	return filepath.Join(env("HOME"), fallback, "muninn")
}

func newParser(cli *CLI, env func(string) string, out, errOut io.Writer, exit func(int)) (*kong.Kong, error) {
	cfgDir := xdgDir(env, "XDG_CONFIG_HOME", ".config")
	return kong.New(cli,
		kong.Name("muninn"),
		kong.Description("Local memory store for coding agents."),
		kong.Writers(out, errOut),
		kong.Exit(exit),
		kong.Vars{
			"data_dir": xdgDir(env, "XDG_DATA_HOME", filepath.Join(".local", "share")),
			"key_file": filepath.Join(cfgDir, "age.key"),
			"version":  version,
		},
		kong.Configuration(kongyaml.Loader, filepath.Join(cfgDir, "config.yaml")),
	)
}

func parseGlobals(args []string, envMap map[string]string) (Globals, error) {
	var cli CLI
	k, err := newParser(&cli, func(s string) string { return envMap[s] }, io.Discard, io.Discard, func(int) {})
	if err != nil {
		return Globals{}, err
	}
	_, err = k.Parse(args)
	return cli.Globals, err
}

func run(args []string, env map[string]string) (stdout, stderr string, err error) {
	return runIO(args, env, strings.NewReader(""))
}

func runIO(args []string, env map[string]string, in io.Reader) (stdout, stderr string, err error) {
	var out, errOut strings.Builder
	err = execute(context.Background(), args, func(s string) string { return env[s] }, in, &out, &errOut)
	return out.String(), errOut.String(), err
}

func execute(ctx context.Context, args []string, env func(string) string, in io.Reader, out, errOut io.Writer) error {
	var cli CLI
	exited := -1
	k, err := newParser(&cli, env, out, errOut, func(c int) { exited = c })
	if err != nil {
		return err
	}
	kctx, err := k.Parse(args)
	if exited == 0 {
		return nil // --help/--version: kong keeps parsing after exit(0), so its error is noise
	}
	if exited > 0 && err == nil {
		err = fmt.Errorf("exit %d", exited)
	}
	if exited > 0 || err != nil {
		return err
	}
	kctx.Bind(&rt{ctx: ctx, out: out, err: errOut, in: in, env: env, app: k})
	return kctx.Run(&cli.Globals)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	env := os.Getenv
	if err := execute(ctx, os.Args[1:], env, os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "muninn:", err)
		os.Exit(1)
	}
}

func (g *Globals) openStore() (*store.Store, error) {
	if err := os.MkdirAll(g.DataDir, 0o700); err != nil {
		return nil, err
	}
	return store.Open(filepath.Join(g.DataDir, "muninn.db"))
}

func (g *Globals) projectID(r *rt) string {
	if g.Project != "" {
		return g.Project
	}
	wd, _ := os.Getwd()
	return project.Detect(r.ctx, wd)
}
