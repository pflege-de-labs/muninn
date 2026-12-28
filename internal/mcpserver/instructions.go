package mcpserver

const Instructions = `muninn stores lessons learned across coding sessions.
- Search (memory_search) before non-trivial work, and after a failure that may have a known fix.
- Save (memory_save) a lesson after a non-obvious fix or a user correction.
- Search first to avoid duplicates; update an existing memory instead of saving a new one.
- Set applicability to say when the lesson applies; use global=true for cross-project lessons.
- If memory_get lists open_conflicts, tell the user; never resolve, edit or delete conflict copies yourself.
- Never store secrets, credentials, hostnames, customer or personal data.
- To offer memories to an OKF bundle, ask the user to run the okf_contribute prompt.`
