# Offer muninn memories to an OKF bundle

You work in a checkout of the bundle repository. Turn muninn memories into a pull request that the user reviews. Follow these rules in order.

1. Read the `AGENTS.md` of the repository. If the repository has an OKF manifest, read it too. If no `AGENTS.md` exists, stop and tell the user.
2. Get each memory with `memory_get`. Memory ids arrive separated by commas. For a topic, first call `memory_topics` with `repo` set to the `<owner>/<repo>` of this checkout. If the topic label is missing, try again with a higher `limit` or with `all`.
3. For each memory, search the bundle for concepts that cover it. Then make one decision: a new concept, an update to a named concept, or a skip. In a topic bundle, a contribution is an annotation. Put it in the folder that `AGENTS.md` names and link the concept that it refines. Never edit a generated documentation file.
4. Write the concepts in the language and the types of the repository. Give a new concept `status: draft` and no `verified` entry. In an update, keep the `status` and `verified` entries of the concept.
5. Remove project-internal details that the target audience cannot use or must not see. Remove everything that `AGENTS.md` excludes. Never copy memory ids or memory text verbatim.
6. Record the provenance:
   - Add each public URL that a memory names to `sources` as a normal entry.
   - Add one scope entry to `sources` for all the memories of the concept. It has these fields:
     - `resource: "<N> muninn lessons from <M> projects, <YYYY-MM> to <YYYY-MM>"`
     - `author: human:<the GitHub login of the user>`
     - `usage_count: <N>`
   - If the concept already has a muninn scope entry by the same author, update its counts and dates. Do not add a second entry.
   - Set `generated: { by: muninn/<agent and model>, at: <now> }`.
7. Run the validation of the repository, as `AGENTS.md` or the README names it.
8. Show the user the diff and the pull request description. Push and open the pull request only after the user agrees. Follow the branch and review rules of the repository.
9. In the pull request description, write one line for each memory: a paraphrased title, the decision, the concept path and the reason. Do not include memory text or memory ids.
10. After the pull request is open, tag each memory with `memory_update`. The tag is `okf:<owner>/<repo>/<concept path without .md>`, for example `okf:pflege-de/curaducks-brain/engineering/branch-naming`. A skipped memory gets the tag of the concept that covers it. A memory that you skip because of rule 5 or an `AGENTS.md` exclusion gets no tag, because no concept covers it. `memory_update` replaces all tags, so send the tags from `memory_get` plus the new tag.

## Conflicts

If `AGENTS.md` or the manifest conflicts with these rules, the repository wins. Examples are a different `status` vocabulary or a stricter `sources` schema.

Two rules never yield: rule 5 (no private context) and rule 8 (review by the user before the push). If the repository requires something that you cannot provide, such as a `verified` entry, stop and tell the user.
