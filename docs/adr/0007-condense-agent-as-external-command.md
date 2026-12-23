# Condense agent as an external command with JSON on stdin and stdout

* Status: accepted
* Date: 2026-12-11

## Context and Problem Statement

`muninn condense` needs an AI agent to find overlapping and superseded memories and
to write a synopsis. Muninn promises no network calls except to the user's remote.
The roadmap left the interface open: a stdin/stdout JSON contract or MCP.

## Considered Options

1. An external command from the configuration, with a prompt and JSON on stdin and a
   JSON answer on stdout.
2. Muninn calls a model API itself.
3. Muninn exposes the clusters through MCP, and an agent session processes them.

## Decision Outcome

Chosen option 1. The configuration key `condense-agent` names the command, for example
`claude -p` or a wrapper script around a local model. It has no default. Muninn starts
it once per cluster with `sh -c` and a timeout, and validates the answer strictly:
ids must come from the cluster, and every synopsis must pass `Validate`. An answer
that fails validation skips the cluster.

The agent reads memory text, and that text can hold instructions. Muninn therefore
isolates the agent from the user's own agent setup:

* The command runs in the system temp directory, not in the current project.
* Its environment holds `MUNINN_CONDENSE_AGENT=1`. With this marker, muninn hooks print
  nothing, and `muninn mcp` refuses to start. The agent cannot call muninn tools.
* The command runs in its own process group, which is killed at the timeout. Its
  output is capped.
* The README example turns off MCP servers, tools and customizations:
  `claude -p --safe-mode --strict-mcp-config --tools ""`.

### Consequences

* Good: muninn itself makes no new network calls. The user decides where plaintext
  memories go.
* Good: tests replace the agent with the test binary, the same way the edit tests
  replace `$EDITOR`.
* Bad: the quality depends on the configured model. `--dry-run` shows the proposals
  before anything changes.
* Bad: `claude -p` sends plaintext memories to the Anthropic API. The docs say so.
* Bad: the isolation depends on the command. A wrapper script that loads its own
  tools or settings is outside muninn's control.
