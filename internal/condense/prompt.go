package condense

const clusterMarker = "CLUSTER (JSON):\n"

const prompt = `You condense a cluster of similar coding-lessons memories.
Rules:
- Merge only memories that teach the same lesson.
- Keep every fact, invent none, and copy no secrets.
- A memory that a newer one supersedes, or that describes a temporary fix, goes in "archive" with a reason.
- Print only the JSON object, nothing else:
  {"merge":[{"replaces":[ids],"title":"","body":"","applicability":"","kind":"","tags":[]}],"archive":[{"id":"","reason":""}]}
- kind is one of: workflow, correction, debugging_pattern, gotcha, convention.
- Leave memories you do not touch out of the answer.

` + clusterMarker
