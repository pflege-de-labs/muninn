# Roadmap

Not in v1. Ordered by expected value.

## Memories point at the merged concept

Users can already offer memories to OKF bundles (see the README). After a bundle merges a
concept, its memories can point at that concept instead of repeating it. This is a
candidate rewrite with the same review flow as condensing.

Open questions:

- What is the bundle layout for memory-derived concepts: one bundle per org, or one per topic?
- Who owns review in the bundle repositories?
- A memory that was skipped because of privacy or `AGENTS.md` exclusions has no covering concept. It gets no tag, so muninn offers it again.

## Review-after date

An optional date at save time marks a temporary memory for review. Condense then proposes
to archive it once the date passes.

## Remote log compaction

Periodic encrypted snapshot plus trimming of old segments, so new machines do not
replay the full history.
