# Contributions to OKF bundles run in an agent session

* Status: accepted
* Date: 2026-12-28

## Context and Problem Statement

Lessons in muninn help only the agents of the person who saved them. Many of them are
useful to colleagues too. The organization shares knowledge as Open Knowledge Format
(OKF) bundles in GitHub repositories. Each repository sets its own layout, types,
language, exclusions and checks in its `AGENTS.md`. A contribution must also find the
concepts that already cover a lesson, and it must not carry private context.

## Considered Options

1. A headless pipeline, `muninn okf draft --repo <checkout> <ids>`. muninn picks the
   closest concepts and calls the `condense-agent` of ADR 0007 without tools.
2. An agent session with muninn support. The user opens an agent session in the bundle
   checkout. muninn ranks topics, gives a contribution guide and records what went where.

## Decision Outcome

Chosen option 2. The hard parts are the rules of each repository, the matching concepts
and the checks of the repository. An agent with tools in the checkout does all three.

`muninn topics` and the MCP tool `memory_topics` rank groups of related memories. The MCP
prompt `okf_contribute` gives the guide. After the pull request is open, the agent tags
each offered memory with `okf:<owner>/<repo>/<concept path without .md>`.

### Consequences

* Good: muninn makes no GitHub API calls and holds no GitHub token.
* Good: each repository keeps its own rules, tools and checks.
* Good: the `okf:` tag records contributions, and it syncs like every memory change.
* Good: memory text already reaches the agent through the MCP tools of muninn, so no new party gets it until the user approves a pull request.
* Bad: results depend on the session and vary between sessions.
* Bad: a contribution needs an interactive session.
* Bad: only the guide tells the agent to remove private context and to set tags. muninn cannot enforce it.

## Pros and Cons of the Options

### Headless pipeline

* Good: one repeatable command.
* Good: the isolation of the `condense-agent` applies.
* Bad: the most code.
* Bad: muninn has to pick concepts, and this is hard in a large bundle. `pflege-de-labs/okf-kubernetes` has 1399 files.
* Bad: muninn has to run the validator of each repository.
