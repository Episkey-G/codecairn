---
name: codecairn
description: How to work with a codecairn knowledge base (verified, code-anchored team knowledge). Use when a "知识包提示" or codecairn hint appears, before changing code in a repository the knowledge base covers (run `codecairn brief`), before committing (`codecairn review`), when an entry may be stale (`codecairn check`), after re-verifying an entry (`codecairn stamp <id> --note`), or when a session uncovers a fact worth keeping (`codecairn new`).
---

# Working with a codecairn knowledge base

codecairn keeps engineering knowledge as Markdown entries anchored to code: troubleshooting SOPs, flow maps, pitfalls and invariants, change recipes. Each entry records which repository files it is about and the commit it was verified against. The knowledge packs themselves are separate skills; this skill is about the workflow and the commands.

## When to use which command

| Moment | Command | What to do with the result |
|---|---|---|
| A hint names an entry, or the question matches a pack | read that one entry file | Answer from it; follow its entry points into the code. If code and entry disagree, trust the code and say so. |
| No hint, but you suspect the knowledge base has it | `codecairn find "<symptom or question>"` | Read the top entry only if the reasons look right. |
| Before changing code in a covered repository | `codecairn brief <path>` (file, directory, or `repo:path`) | Respect every listed invariant; follow the change recipe's steps and its "easy to miss" list. |
| Before committing | `codecairn review` (in the repository) | Treat each `- [ ]` invariant as a checklist item for the diff. Entries listed as "要复核" rely on code you changed: re-check them. |
| Before acting on an entry (runbook, script, change) | `codecairn check <id>` | FRESH: use it. TOUCHED: use it; the anchored code is still there. CHANGED: read only the listed diff and decide whether the entry is affected. UNKNOWN: use it, and tell the user what could not be verified. |
| `check` says CHANGED / GONE, or `review` lists an entry to re-check | Read the listed diff against every claim in the entry; fix the body first if a claim no longer holds; then `codecairn stamp <id> --note "commits read, what changed, why each claim still holds"` | The stamp takes effect immediately and the note is logged as evidence. If the knowledge base is set to `stamp.mode: human`, it only records a proposal: tell the user to run `codecairn confirm`. |
| A hint says an entry's code changed since it was verified, and you are using that entry | Re-verify it as part of the task (read-repair): `codecairn check <id>` lists the commits and the diff command; read only that diff, fix the body if a claim broke, then `codecairn stamp <id> --note "…"` | Only the entries actually used get re-verified, and the next session gets them fresh. Skip it if the entry turned out to be irrelevant. |
| A hint or `check` says an entry's unverifiable premises (production state, manual steps) have not been reviewed for a long time | Tell the user which premises the answer relies on and ask whether they still hold | git cannot check these; only a person can. If they confirm, the user can run `codecairn stamp <id>` in a terminal to reset the date. |
| The session established a fact the knowledge base lacks | `codecairn new <pack>/<id> --kind <kind> --repo <repo> --path <glob>` | Fill the template, keep `status: draft`, and tell the user. Only do this when the user asks or agrees. |
| You want a claim to be tracked precisely | `codecairn fingerprint <repo>:<path> "<exact text>"` | Add the printed `claims` item when the text is unique. |

Kinds: `op` (do this), `troubleshoot` (symptom → checks), `change` (how to make a kind of change), `pitfall` (invariants of a piece of code), `flow`, `service`, `data`, `fact`.

## Rules

1. Stamp only after reading the diff yourself, and say what you read in `--note`; never stamp to silence a warning. Run `codecairn check <id>` first: stamp only moves an anchor past commits that `check` listed or that `--note` names by hash, and stops before anything newer. Never run plain `codecairn stamp <id>` (no note) or `codecairn confirm`: those are for a human at a terminal.
2. Read one entry at a time; do not load whole packs.
3. Entries are maps, not proof. Cite the entry's status and `verified_at` when you rely on it, and verify against the code before production actions.
4. Production writes (databases, releases, permissions, gateway configuration) are written up as a runbook for the user to execute, not executed by you.
5. When a question was not routed to any entry but you found the answer, mention that it could become an entry; the user decides.
