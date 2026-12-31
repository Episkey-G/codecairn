package cli

import "github.com/Episkey-G/codecairn/internal/i18n"

// usageText is the help text in the user's language (see internal/i18n).
func usageText() string { return i18n.T(usage, usageEN) }

const usageEN = `codecairn: verified, code-anchored engineering knowledge for AI coding agents.

  init [dir] [--pack NAME]           new knowledge base skeleton: config, repo registry, first pack, eval template, .gitignore
  new <pack>/<id> --kind KIND [--repo REPO --path GLOB[,…]] [--title T] [--name N]
                                     entry template for a kind; verified is filled with each repo's current origin/main
  mv <old-id> <new-id> [--name N] | mv --map FILE [--dry-run]
                                     rename an entry: the old id becomes an alias; references, index, route table and
                                     path rules follow; one commit in the knowledge base
  check <id> [--no-fetch]            has the code this entry is anchored to changed since it was verified:
                                     FRESH / TOUCHED / CHANGED / GONE / UNKNOWN
  check --all [--no-fetch] [--notify]
                                     check every entry (one fetch per repo); results go to state/last-check.txt and freshness.json
  organize [--observe] [--conflicts]
                                     tidy up (also runs in the daily schedule; unchanged input costs nothing): pack overview
                                     OVERVIEW.md, a current-picture section for long entries, auto-merge of duplicate entries
                                     anchored to the same code (old id kept as alias), contradictions recorded (--conflicts)
  audit <id>… | --pack P | --all [--deep] [--all-names] [--days N]
                                     find facts an entry missed from the start: names introduced in the N days before its
                                     verified commit or used in its watched code that it never explains (cross-repo first);
                                     --deep asks a model to read the code and point out misleading claims
  stamp <id> --note "…"              agent re-verified an entry: move it to each repo's current origin/main, log the note
                                     (stamp.mode: human only records a proposal for a human to confirm)
  confirm [id…]                      stamp.mode: human: a human reviews proposals in a terminal and confirms them
  stamp <id>                         a human verifies directly, without a note (terminal only)
  fingerprint REPO:PATH "<text>"     check a line can serve as a claim fingerprint (unique at origin/main) and print it
  index                              regenerate each pack's SKILL.md index and the route table from entry frontmatter
  install                            index + link packs into each agent's skill dir + generate path-triggered fallback rules
  recall                             for Q&A services: JSON on stdin (question, optional history), JSON on stdout: the entries
                                     to read, line ranges, original text and freshness; route.recall_model picks when the
                                     local match is unsure, and errors fall back to local matching
  find "<question or symptom>"       model-free matching of related entries (top 3, with the scoring reasons)
  find --context "<question>"        preview the scoped hint, including Ollama and Jev when enabled
  brief <path…>                      before changing code: change recipes, pitfalls and invariants, flows, and freshness
                                     (a file, a directory, a multi-repo project root, or REPO:PATH)
  review [--repo NAME] [--base REF] [--strict]
                                     before committing: entries your diff touches, invariants as a checklist, entries to
                                     re-verify; --strict exits 3 when the diff changes what an entry relies on
  lint                               structure check (0 tokens): repo registry, duplicate ids, supersedes, broken links,
                                     SKILL.md index, entries no prompt can reach; exit 1 on errors
  sync [status|on|off|now]           opt in to pushing commits after successful checks (off by default), show status or push now
  schedule install [--time HH:MM] [--distill] [--scheduler launchd|systemd|cron]
                                     daily run (claim unclaimed repos, check --all --notify, lint), 09:00 by default;
                                     --distill also extracts candidates (calls a model) and works through
                                     queued candidates and changed entries every hour, up to triage.max_usd_per_day (user config)
  schedule status | uninstall | run [--distill] | digest
                                     timer and each knowledge base's last run; remove it; run once now (what the timer
                                     calls); send this week's digest now
  gaps [--days N] [--min N] [--json] knowledge gaps (0 tokens, local logs): prompts asked repeatedly with no hit, routing
                                     misses, troubleshooting entries people keep coming back to, new topics triage held
  gaps draft <key> <pack>/<id> --kind K [--repo R --path P]
                                     turn a gap or new topic into a draft entry (status: draft, claims under "待核实")
  effect [--days N] [--json]         how much the knowledge base helps (0 tokens, local transcripts): similar prompts before
                                     and after, steps before editing, time, tokens, corrections; with an interval
  eval [pack…]                       offline routing replay of each pack's evals.md (and holdout.md); exit 1 on any miss
  eval harvest [--write]             real prompts from the local route log as held-out questions (a fixed fifth; tune never
                                     learns from them), written to each pack's holdout.md
  tune [--write] [--min N] | tune undo <commit>
                                     add triggers from real prompts (0 tokens) when several sessions missed and then opened
                                     the same entry; only if the evals.md replay loses nothing; --write commits each one
  expand [id…] [--max N] [--write]   optional: a model writes how users might ask (doc2query) into the entry's asks;
                                     only if the replay loses nothing; 5 entries without asks by default
  feedback [--review [--limit N]] [--days N]
                                     where the knowledge base wasn't used well and what was done: should-have-used and wrong
                                     entry (feed tune); --review has a model check opened entries for wrong or missing points
  decisions [--action A] [--all] | decisions agree|disagree <key> [--note TEXT]
                                     the mode of each automatic action (triage, reverify, tune) and what observe mode would
                                     have done; agree or disagree, then switch <action>.mode to auto
  bench [pack…] --models M1,M2 [--baseline] [--judge M] [--out REPORT.md] [--workers N]
                                     answer benchmark: give each pack's evals.md questions to several models, score key points,
                                     compare quality, tokens and cost; --baseline also runs without the knowledge base
  models                             models you can use: built-in presets, models in config, and whether keys are set
  status [--html [--open] [--out FILE]]
                                     everything on one screen: knowledge, what's stale, the pipeline, what waits for you
  inbox [done <file…>]               candidate cards and verification proposals waiting; done archives handled cards
  distill [--since D] [--limit N] [--dry-run] [--notify]
                                     extract candidate facts from new sessions and auto memory (cheap model)
  triage [--dry-run | --observe] [--limit N] | triage undo <commit>
                                     triage candidates against the code: merge or archive what the code settles (a revertible
                                     commit each), leave only what the code can't settle; --dry-run still calls the model
  reverify [<id>…] [--dry-run | --observe] [--limit N] | reverify undo <commit>
                                     re-verify CHANGED / TOUCHED entries against the diff: re-stamp if still true, correct
                                     from the code if not (quotes checked verbatim, independent second check), else leave it
  memory repairs [id] [--json]     list local repair suggestions and independent checks
  memory facts <id> [--json]        show per-fact status, source locations and local fingerprints
  memory search "<query>"            search local facts and return source lines
  memory read <id> [line]            show a short outline or expand the section containing the line
  memory history "<query>"           search prompts already logged for this directory
  memory handoff "<progress and next step>" | memory handoff --clear | memory resume
                                     keep a local handoff per directory and review recent questions
  memory [--json] | memory check [--limit N] [--dry-run] [--observe|--auto] | memory undo <note>|--all
                                     check code claims in the agents' own memories (Claude Code auto memory, Codex) against
                                     the code; with memory.mode: auto, stale notes get a dated note with evidence (revertible)
  report [SINCE]                     per-session use of the packs and what was distilled
  hook <prompt|tool|stop|instructions|session> [--agent claude|codex]
                                     called by agent hooks: read the event on stdin, write what to inject on stdout
  hooks install codex                back up and merge user hooks.json, then review with /hooks in Codex CLI
  hooks --print [--agent codex] [--command CMD]
                                     print the hooks snippet for Claude Code settings.json (--agent codex: ~/.codex/hooks.json)
  doctor                             self-check: binary, git, which knowledge base this directory uses, repos, route table,
                                     Claude Code and Codex hooks (missing or doubled), hook errors, model keys, the timer
  ui [--port N] [--no-open] [--read-only] [--view inbox|entries|lint|obs]
                                     open the local web page: browse knowledge, what needs re-checking, how it is used
  claim [DIR --to KB | --ignore | --auto]
                                     repositories no knowledge base claims: list them; --to assign one; --ignore stop
                                     recording it; --auto what the daily run does (same org → that KB, new org → new KB)
  root [PATH]                        show which knowledge base is used; with a path, make it the default

Global: --root <knowledge base dir> (or CODECAIRN_ROOT). Output language: CODECAIRN_LANG=zh|en,
lang: in ~/.config/codecairn/config.yml, or the system locale.
Exit codes: 0 ok (whatever the freshness), 2 usage or data error.
`
