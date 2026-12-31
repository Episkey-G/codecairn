<p align="center">
  <img src="docs/assets/logo.svg" width="96" height="96" alt="codecairn logo">
</p>

<h1 align="center">codecairn</h1>

<p align="center"><b>Verified, code-anchored engineering knowledge for AI coding agents.</b></p>

<p align="center">
  <a href="https://github.com/Episkey-G/codecairn/actions/workflows/ci.yml"><img src="https://github.com/Episkey-G/codecairn/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License: MIT"></a>
  <img src="https://img.shields.io/badge/go-%E2%89%A51.24-00ADD8.svg" alt="Go 1.24+">
  <img src="https://img.shields.io/badge/agents-Claude%20Code%20%7C%20Codex-7b8cff.svg" alt="Claude Code | Codex">
  <img src="https://img.shields.io/badge/status-pre--alpha-orange.svg" alt="Status: pre-alpha">
</p>

<p align="center">
  <a href="#how-it-works">How it works</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#connect-your-agent">Connect your agent</a> ·
  <a href="#setup-guide-for-ai-agents">Setup guide for AI agents</a> ·
  <a href="#commands">Commands</a> ·
  <a href="spec/ENTRY-FORMAT.md">Entry format</a> ·
  <a href="docs/ARCHITECTURE.md">Architecture (中文)</a>
</p>

<p align="center"><sub>A cairn is the stack of stones hikers leave to mark a trail that someone has already walked and checked.</sub></p>

## What is codecairn?

**codecairn gives coding agents the things they cannot work out by reading the code**: troubleshooting SOPs, flow maps across services, pitfalls and invariants, change recipes. Each entry says which code it is about and which commit it was verified against. It shows up on its own when the agent touches that code, and when the code moves, codecairn says exactly which claim to re-check. The default setup uses Markdown in git and local keyword search. Embeddings and hosted decisions are [optional](#optional-retrieval).

| Part | What it does | You use it when |
|---|---|---|
| **Entries** | Markdown with anchors (repo, paths, line fingerprints) and the commit each was verified against | you want knowledge that is reviewed like code and travels with the team |
| **Hooks** | route prompts and file reads to the right entry using local rules and BM25 by default | you want the agent to see the pitfall *before* it edits the file |
| **Maintenance** | daily check against `origin/main`; optional AI triage and re-verification, each write quoted against the code and revertible | you want the knowledge to stay true without babysitting it |

<p align="center">
  <img src="docs/assets/workflow.svg" width="900" alt="How codecairn works: code repos and agent sessions feed knowledge packs in git; hooks deliver the right entry to the agent">
</p>

## How it works

### Knowledge anchored to code

An entry is a Markdown file with frontmatter. Its anchors say which repository, paths and even which single lines of code it is about, and `verified` records the `origin/main` commit it was checked against, per repository. One entry can span several repositories, which is how a request path through a set of microservices gets written down once.

<p align="center">
  <img src="docs/assets/ui-anchors.png" width="860" alt="An entry's sources in codecairn ui: anchored repo, verified commit and claims">
  <br><sub>An entry's claims, each pinned to a unique line of code, with the commit it was verified at.</sub>
</p>

### Knows when it's stale, claim by claim

`codecairn check` asks git what moved since each entry was verified, then looks for every claim's fingerprint line. A commit that only touched the file is TOUCHED and raises no alert; a claim whose line disappeared is CHANGED, and the output names the claim and the diff to read. Nothing that can't be checked is ever reported fresh.

<p align="center">
  <img src="docs/assets/freshness.svg" width="900" alt="Freshness states: FRESH, TOUCHED, CHANGED, GONE, UNKNOWN">
</p>

### Shows up where the work is

Hooks run on every prompt and every file the agent reads, edits or greps, using local matching by default. They match symptoms, error codes, trigger phrases (mixed Chinese and English included) and paths, and inject one line per entry with its freshness and a short gist. If nothing matches but the session is inside an anchored repository, the agent gets a shortlist of up to three entries once, so it can pick an entry asked about in other words.

<p align="center">
  <img src="docs/assets/hint.svg" width="900" alt="A prompt hint injected by codecairn">
  <br><sub>A real hint from <code>examples/kb</code>. Hints use the language the entries are written in.</sub>
</p>

### Keeps itself up to date

A daily job (launchd, systemd or cron) checks every knowledge base. With `--distill` it also turns new sessions into candidate facts and triages them: duplicates are merged, additions the code supports are appended, sentences the code proves wrong are replaced after an independent second check, and contradictions the code can't settle are noted on the entry. Entries whose code changed are re-verified. Every write quotes the remote main branch, is checked verbatim, lands as its own commit and has an `undo`. Each automatic action can run `off`, `observe` (record what it would do) or `auto`, and a weekly digest says what was done.

### Shows what it's worth

Every hint leaves a receipt: was the entry opened, did the problem come back. `codecairn eval` replays routing offline on each pack's questions, `codecairn effect` compares similar prompts before and after the knowledge base existed (steps before editing, time, tokens, corrections), and `codecairn bench` scores models answering with and without it.

<p align="center">
  <img src="docs/assets/eval.svg" width="900" alt="codecairn eval: offline routing replay on examples/kb">
  <br><sub>Routing replay on <code>examples/kb</code>: each pack carries its own positive and negative questions.</sub>
</p>

<p align="center">
  <img src="docs/assets/ui-entries.png" width="860" alt="codecairn ui: file tree, note with properties, and a local graph with backlinks">
  <br><sub><code>codecairn ui</code>: a local page (no server, no database) with a file tree, tabs, backlinks, outline and a graph of how entries relate.</sub>
</p>

## Why codecairn?

- **Verified against a commit, per repository.** "Is this still true?" becomes a `git log`, not a guess.
- **Stale at the level of a claim.** TOUCHED vs CHANGED keeps alerts rare and precise, so people keep reading them.
- **Delivered at the moment of need.** Prompt and file hooks use explainable local matching by default.
- **No write without evidence.** AI keeps the knowledge current, but every verdict quotes the code and every write can be undone.
- **Measured, not assumed.** Receipts, offline replay, before/after comparison and a model benchmark ship with it.
- **Nothing to operate.** One static binary and git; work and personal knowledge stay apart automatically.

## How it compares to memory tools


Memory tools remember *what happened* in conversations and recall it by similarity. codecairn keeps *what is true about the code*. Use both: memory for the journey, codecairn for the verified conclusions.

| | Memory tools | codecairn |
|---|---|---|
| A unit of knowledge is about | a conversation | anchors: repo, paths, line fingerprints |
| Staleness | time decay or model reconciliation | `git log <verified>..origin/main -- <watched paths>`, per repo |
| Delivery | similarity recall per prompt | prompt routing **and** file context when the agent reads, edits or greps anchored code |
| Who can write | the model, auto-accepted | AI, only with code quotes checked verbatim; logged and revertible in git; optional human confirmation |
| Infrastructure | daemon or server, DB, often embeddings | git and one static binary |

codecairn also checks the memory your agents already keep. `codecairn memory check` reads the Claude Code auto memory and Codex memories that belong to your registered repositories, picks the notes that make claims about code, and checks each against a snapshot of the remote main branch: still accurate, stale, or not checkable from the code. A note is called stale only when the quoted code is found verbatim on main, the quoted file has no unmerged local changes, and an independent second prompt confirms the contradiction. By default (`memory.mode: observe`) results are only recorded (`codecairn memory` lists them). With `memory.mode: auto`, a stale note gets one dated line after it saying what is true now and where (the note itself is untouched; `codecairn memory undo --all` removes the lines). On the author's machine 15 of 40 sampled code notes (38%) were stale.

> Status: pre-alpha. The engine is being extracted from a private prototype that has run daily on two internal systems for two months (~430 agent sessions). Interfaces will change. Output follows your locale (`CODECAIRN_LANG=en|zh`, or `lang:` in `~/.config/codecairn/config.yml`): help and `doctor` are translated so far, the rest of the CLI and the web page still speak Chinese.

## Quick start

| I want to… | Do this |
|---|---|
| see it work in two minutes | install, then [try it on this repo](#1-try-it-on-this-repo) |
| write down what my team knows | [start your own knowledge base](#2-start-your-own-knowledge-base) |
| have my agent set everything up | give it the [setup guide for AI agents](#setup-guide-for-ai-agents) |
| keep knowledge current without effort | [daily check](#daily-check) and [nothing needs you](#nothing-needs-you) |
| use DeepSeek, MiniMax or another API | [other models](#other-models-deepseek-minimax-openai-compatible) |

### Install

```bash
curl -fsSL https://raw.githubusercontent.com/Episkey-G/codecairn/main/scripts/install.sh | sh
```

A single static binary for macOS and Linux (amd64, arm64) goes to `~/.local/bin`; the checksum is verified. Pin a version with `CODECAIRN_VERSION=0.1.0`, or build from source with Go 1.24+: `git clone https://github.com/Episkey-G/codecairn && cd codecairn && make install`.

### 1. Try it on this repo

`examples/kb` is a real knowledge base about codecairn itself, anchored to this repository's code (it is also what we use while developing codecairn):

```bash
git clone https://github.com/Episkey-G/codecairn && cd codecairn
make install                                             # ~/.local/bin/codecairn
codecairn --root examples/kb check --all --no-fetch      # 5 entries, freshness per anchored claim
codecairn --root examples/kb find "想加一个新的 hook 事件"   # model-free routing, with the reasons
codecairn --root examples/kb brief codecairn:internal/match
codecairn --root examples/kb review --repo codecairn     # your uncommitted changes → invariants checklist
codecairn --root examples/kb eval                        # offline routing replay
codecairn --root examples/kb ui                          # local web page: browse, review queue, observability
```

### 2. Start your own knowledge base

```bash
codecairn init ~/team-kb --pack payments        # skeleton: config, repo registry, first pack, eval template
codecairn root ~/team-kb                        # make it the default
echo "payments-api = ~/code/payments-api" >> ~/team-kb/repos.conf
codecairn --root ~/team-kb new payments/refund-idempotency \
    --kind pitfall --repo payments-api --path 'internal/refund/**'
codecairn install && codecairn doctor           # link packs into agent skill dirs, then self-check
```

More in [Install and start a knowledge base](#install-and-start-a-knowledge-base). Or hand the whole job to your agent: point it at the [setup guide for AI agents](#setup-guide-for-ai-agents).

## Connect your agent

| Agent | How | Details |
|---|---|---|
| **Claude Code** | `/plugin marketplace add Episkey-G/codecairn`, then `/plugin install codecairn@codecairn`; or paste `codecairn hooks --print` into your settings | [Claude Code plugin](#claude-code-plugin) |
| **Codex** | run `codecairn hooks install codex`, then review and trust with `/hooks` in Codex CLI | [Codex](#codex) |
| **Anything else** | `codecairn install` links packs as Agent Skills and writes path-triggered rules as a fallback; `codecairn find` / `brief` / `review` work from any shell | [Commands](#commands) |

Both agents get the same hooks: prompt routing, hints when a file or command touches anchored code, the session-start check, and capture for `distill`. `codecairn doctor` checks that they are wired up, and only once.

## Common issues

- **No hints in a session.** Run `codecairn doctor` inside the repository: it says which knowledge base the directory maps to, whether the hooks are wired up (and not twice), and whether the route table is current. A repository no knowledge base claims gets no hints by design; `codecairn claim` assigns it.
- **Everything is UNKNOWN.** The repository is not in `repos.conf`, the path is wrong, it is a shallow clone, or the `verified` commit is not in your clone. `codecairn check <id>` names the reason.
- **Hints fire twice in Claude Code.** Both the plugin and `hooks --print` in settings are active; keep one.
- **Output is in the wrong language.** Set `CODECAIRN_LANG=en` (or `zh`), or `lang:` in `~/.config/codecairn/config.yml`; timers and hooks often run without your shell's locale.
- **macOS blocks the binary.** Binaries installed with the script are not quarantined; if you downloaded one in a browser, run `xattr -d com.apple.quarantine ~/.local/bin/codecairn`.

## Setup guide for AI agents

If a user asks you (an AI coding agent) to install codecairn or connect it to their work, follow these steps in order. Each step ends with a check; stop and report to the user if a check fails. Run commands yourself; ask the user only where a step says so.

**1. Prerequisites.** `git` and `curl`. No server, database or API key is needed. Go 1.24+ only if you build from source.

**2. Install the binary.**

```bash
curl -fsSL https://raw.githubusercontent.com/Episkey-G/codecairn/main/scripts/install.sh | sh
codecairn doctor        # check: the binary and git are found
```

If the script reports no release or an unsupported platform, build from source instead: `git clone https://github.com/Episkey-G/codecairn && cd codecairn && make install`.

If `codecairn` is not found, `~/.local/bin` is missing from `PATH`: tell the user which shell profile to add it to.

**3. Get a knowledge base.** Ask the user which case applies:

- *The team already has one* (a git repository of packs): clone it, then `codecairn root <dir>` to make it the default.
- *Start a new one*: `codecairn init ~/team-kb --pack <name>`, then `codecairn root ~/team-kb`. Suggest the user puts it in its own git repository; it must never be committed into a code repository.

Check: `codecairn root` prints the knowledge base and why it was chosen.

**4. Register the code repositories** the knowledge is about, one per line in `<kb>/repos.conf`: `name = path`, or `@name = path` for a project root holding several repositories. Use the user's real local paths. Check: `codecairn doctor` lists every repository; fix what it flags (wrong path, shallow clone, no remote) or tell the user.

**5. Separate work and personal knowledge** (only if the user has more than one knowledge base). Add each one to `~/.config/codecairn/config.yml` under `workspaces:` (see the example in [Install and start a knowledge base](#install-and-start-a-knowledge-base)). Sessions then pick the knowledge base by the git repository they run in. Check: run `codecairn root` from inside a repository of each knowledge base.

**6. Connect the agent.**

- *Claude Code*: ask the user to run `/plugin marketplace add Episkey-G/codecairn` and `/plugin install codecairn@codecairn` (you cannot run slash commands). Without the plugin, merge the output of `codecairn hooks --print` into `.claude/settings.json` (all projects: `~/.claude/settings.json`). Use one or the other, never both, or every hook fires twice.
- *Codex*: run `codecairn hooks install codex`, then ask the user to review and trust the four codecairn commands with `/hooks` in Codex CLI.

Then run `codecairn install` to link the packs into the agents' skill directories. Check: `codecairn doctor` shows the hooks for each agent you set up.

**7. Add the first entry** (new knowledge bases only): `codecairn new <pack>/<id> --kind <kind> --repo <repo> --path <glob>` creates a template with `verified` filled in. Fill it from what you can read in the code and leave `status: draft`. Then run `codecairn index`, `codecairn lint` and `codecairn eval`. Check: `codecairn find "<a question the entry answers>"` returns it.

**8. Daily maintenance** (ask the user first, because it installs a timer): `codecairn schedule install --time 09:00`. Add `--distill` only if the user agrees to spend model quota on turning sessions into new knowledge. Check: `codecairn schedule status`.

**9. Finish.** Tell the user what you set up, and that `codecairn ui` opens a local page to browse the knowledge and see what is used.

After setup, the plugin's skill ([plugin/skills/codecairn/SKILL.md](plugin/skills/codecairn/SKILL.md)) tells agents how to work with the knowledge day to day: `brief` before editing, `review` before committing, `check` and `stamp --note` when an entry's code has changed.

## What an entry looks like

Full format: [spec/ENTRY-FORMAT.md](spec/ENTRY-FORMAT.md).

```yaml
---
name: Signature check order
title: Signature check must run before IAM
type: ref
kind: pitfall            # op | troubleshoot | change | pitfall | flow | service | data | fact
status: verified
triggers: [signature check]
symptoms: ["returns 170 signature error"]
anchors:
  - repo: auth-service
    paths: [internal/auth/**]   # agent touches these → entry surfaces
    verified: 1a2b3c4d5e6f      # origin/main when last verified
verified_at: 2026-12-02
---
One-line conclusion, entry points, invariants, how to verify.
```

## Commands

```
codecairn init [dir] --pack P    new knowledge base skeleton
codecairn new P/ID --kind K --repo R --path GLOB [--name N]   entry template for a kind, `verified` filled from origin/main;
                                 ids follow the pack's naming convention (`naming:` in codecairn.yml, see the spec)
codecairn mv OLD NEW [--name N] | mv --map FILE [--dry-run]
                                 rename entries: the old id becomes an alias (old links, logs and evals keep resolving),
                                 references in the packs, SKILL.md index, route table and path rules are rewritten,
                                 one commit in the knowledge base's git
codecairn audit <id>… | --pack P  facts an entry missed from the start, which `check` (diffs after the verified commit) cannot see:
                                 names its watched code uses (shared across repos first) or added in the 90 days before it was
                                 verified, that the entry never explains; `--deep` has a model read the code for misleading claims
                                 `--ack a,b` records names checked and found irrelevant (audit_ignore) so they stop showing up.
                                 The daily run does this for every entry, asks the model about each new lead once, and files the
                                 answers as candidate cards for triage; `check` also turns TOUCHED into CHANGED when a commit adds
                                 such a name the entry never mentions
codecairn check --all            FRESH / TOUCHED / CHANGED / GONE / UNKNOWN per entry, with the exact diff to read.
                                 TOUCHED = commits touched watched files, but the entry's fingerprints / mentioned
                                 identifiers are untouched: probably still true, no alert
codecairn stamp <id> --note "…"   agent re-verified an entry: move it to the commits it actually reviewed, log the note as evidence
                                 (only commits listed by `check` or named in the note count; later ones keep the anchor behind)
                                 (stamp.mode: human → only a proposal, which a human confirms with `confirm`)
codecairn confirm [id…]          human mode only: review proposals in a terminal and confirm them
codecairn fingerprint repo:path "text"   check a line can serve as a claim fingerprint (unique at origin/main)
codecairn find "<symptom>"       model-free, explainable routing
codecairn recall                 for Q&A services: question and history as JSON on stdin, entries to read as JSON on stdout
codecairn brief <path…>          before changing code: change recipes, pitfalls and invariants for that area, with freshness
codecairn review [--base REF]    before committing: entries your diff touches, invariants as a checklist,
                                 entries to re-verify, and changed files no knowledge covers yet
                                 (--strict: exit 3 if your diff changed what an entry relies on; for pre-push/CI)
codecairn eval [pack…]           offline routing replay: run each pack's evals.md questions (and holdout.md) through the
                                 model-free router; exit 1 on any miss. Run it before and after tuning
codecairn eval harvest [--write] real prompts as held-out questions: a fixed fifth of logged prompts (by hash) where the
                                 agent then opened an entry go to the pack's holdout.md; `tune` never learns from them
codecairn gaps [--days N]        knowledge gaps, 0 tokens, local logs only: prompts asked in several sessions that no entry
                                 matched (prompts that only steer the agent, like "continue" or "commit and push", don't
                                 count), prompts after which the agent found an entry by itself (routing gaps), troubleshooting
                                 entries many sessions keep coming back to (recurring problem), and new topics triage had no
                                 entry for; `gaps draft <key> <pack>/<id> --kind K` turns one into a draft entry
codecairn tune [--write]         add triggers from real prompts, 0 tokens: when several sessions asked something that matched
                                 nothing and then opened the same entry, propose a phrase from their prompts; only proposed if
                                 the evals.md replay loses nothing. --write commits each one (`tune undo <commit>`)
codecairn feedback [--review]    usage feedback: when the knowledge base wasn't used well, and what was done about it.
                                 0 tokens: a prompt that matched nothing after which the agent opened an entry or read code
                                 an entry covers (should have used it), or a prompt whose hinted entries were all ignored for
                                 another one (wrong entry); both feed `tune`. --review (daily run, `feedback.auto`, at most
                                 `feedback.max_items` 10, counts toward the monthly budget) reviews opened entries and direct
                                 hints followed by a possible correction. Evidence-backed candidates go to a card that
                                 triage verifies against the code and writes like any other (revertible commit)
codecairn decisions              autonomy per action: triage, reverify and tune each run `off`, `observe` (record what it
                                 would do, change nothing) or `auto` (`<action>.mode` in codecairn.yml); mark observed
                                 decisions `agree` / `disagree`, and switch to auto once you agree with enough of them
codecairn doctor                 self-check: binary, git, which knowledge base this directory uses, repos (missing, no remote,
                                 shallow), route table, hook activity and errors, model keys, Claude Code plugin vs settings
                                 hooks firing twice, Codex hooks, the daily timer
codecairn lint                   model-free structural check: unregistered repos, duplicate ids, dangling
                                 `supersedes` and links, stale SKILL.md index, entries nothing can ever hint
codecairn sync [status|on|off|now]  opt in to pushing this knowledge base’s commits after maintenance (off by default)
codecairn schedule install       daily `check --all` + `lint` via launchd / systemd / cron (`--time HH:MM`,
                                 `--distill` to also extract candidates, which costs tokens); `status`,
                                 `uninstall`, `run` (what the timer calls, also handy by hand)
codecairn claim [DIR --to KB | --ignore | --auto]   repositories you worked in that no knowledge base claims yet;
                                 assign one to a knowledge base or ignore it; --auto does what the daily run does
codecairn install                link packs into agent skill dirs; generate fallback path rules
codecairn hook <kind>            hook entry point (prompt / tool / stop / instructions)
codecairn hooks install codex             merge user hooks and back up the original file
codecairn hooks --print [--agent codex]   print the Claude Code hooks snippet (or Codex's ~/.codex/hooks.json)
codecairn distill                cheap-model extraction of candidate facts into an inbox (never edits packs);
                                 Claude via `claude -p`, or DeepSeek / MiniMax / any OpenAI- or Anthropic-compatible API
codecairn bench --models M1,M2   answer eval: the same questions to several models with the knowledge base's context
                                 (and without, `--baseline`), scored by key points; compares accuracy, tokens and cost
codecairn models                 providers, whether each key is set, and the models you can pick
                                 (keys can also be entered on the ui's 模型 page; stored in the OS keychain)
                                 every call's cost and input/output/cache tokens go to .state/distill-log.jsonl;
                                 `distill.monthly_budget_usd` caps a calendar month (pauses until next month,
                                 or `on_budget_exceeded: warn` to only warn)
codecairn triage [--dry-run]     auto-triage candidates against the code: merge what the code supports into the entry,
                                 archive what it refutes, leave only what code can't answer for you (`triage undo <commit>`)
codecairn inbox                  review candidates
codecairn report                 how sessions used the knowledge, and hint efficacy: hinted → opened,
                                 hinted but never opened (noisy triggers), opened without a hint (routing gaps)
codecairn status [--html --open] one view of everything: entries by pack / kind / status, freshness, what needs
                                 review, and the pipeline (captured → distilled → candidates → proposals).
                                 --html writes a searchable local page to state/status.html (mode 0600, never uploaded)
codecairn ui [--port N] [--view V]
                                 local read-only web page (127.0.0.1 only, embedded in the binary): categories
                                 (one card per pack) and what the AI did, entries with anchors, backlinks and their
                                 change history (every commit with its diff, who made it and the undo command), a
                                 knowledge-base-wide change log, candidates to verify, a model-free lint
                                 page, and observability: knowledge usage over 7/30/90 days (per pack and entry:
                                 hinted, opened after the hint, found without a hint, never used), problems (should
                                 have used, wrong entry, entry wrong or incomplete, automatic edits that were undone,
                                 hook and scheduled-run errors, model cost) with links to each entry and its change
                                 history, the routing log incl. out-of-scope hits, and distill cost. Refreshes live when files change; switches between workspaces
                                 Started from a terminal, it can also archive candidate cards, confirm or reject
                                 verification proposals, re-check and stamp entries (a one-time token in the opened
                                 URL; launched by an agent without a terminal it stays read-only; --read-only forces it)
```

## Install and start a knowledge base

```bash
git clone https://github.com/Episkey-G/codecairn && cd codecairn
make install                                   # ~/.local/bin/codecairn, a single static binary

codecairn init ~/team-kb --pack payments       # config, repo registry, first pack, eval template, .gitignore
echo "payments-api = ~/code/payments-api" >> ~/team-kb/repos.conf
codecairn --root ~/team-kb new payments/refund-idempotency \
    --kind pitfall --repo payments-api --path internal/refund/**   # entry template, `verified` filled in
codecairn install                              # link packs into agent skill dirs
codecairn hooks --print                        # paste into your project's .claude/settings.local.json
```

List your knowledge bases in `~/.config/codecairn/config.yml`. You don't list directories: hooks pick the knowledge base by the git repository the session is in, so work and personal knowledge never mix:

```yaml
workspaces:
  - name: work
    root: ~/team-kb
  - name: personal
    root: ~/notes/kb
fallback: none          # a repository no knowledge base claims gets no hints
```

How a session finds its knowledge base (`codecairn root` prints which one and why):

1. **A registered repository**: the session is inside a repository listed in that knowledge base's `repos.conf`, or in another clone of one.
2. **The same owner**: the repository's remote has the same host and organization as repositories that knowledge base already has (for example `git.example.com/platform`), and no other knowledge base claims that owner. It is registered in `repos.conf` automatically and the change is noted in `log.md`. Your personal GitHub repositories never land in a work knowledge base this way, because the owner differs.
3. **Nobody claims it**: no hints and no tokens spent during the session; it is only noted in `~/.local/state/codecairn/unclaimed.jsonl`. The daily job then claims it on its own (`auto_kb`, on by default): a repository from an organization nobody claims yet (your personal GitHub, a new company) gets **its own knowledge base**, `codecairn-<org>` next to your first one, registered in your config with `remotes: [<host>/<org>]`, so later repositories of that organization land there without asking and work knowledge never mixes with it. Repositories without a remote are left alone. `codecairn claim` still lists what's left; `--to <kb>` and `--ignore` decide by hand; `auto_kb: off` turns the automatic part off.

Inside a knowledge base, knowledge is grouped by **project**, not by repository: a repository under an `@project` root in `repos.conf` belongs to that project; under a `match` directory, to the first directory below it (`~/work/new-biz/api` → `new-biz`); otherwise it is its own project. When triage creates the first entry for a project that no pack covers yet (no pack named after it, and no entry anchored to one of its repositories), it creates a pack for it with a unique naming prefix in `codecairn.yml` and links it into the skill directories, in the same commit as the entry.

Optional keys: `match: [~/code/]` (directory prefixes, checked first, as before), `remotes: [github.com/acme]` (owners a knowledge base claims before it has any of their repositories), and a top-level `exclude: [~/Downloads]`.

Inside a knowledge base, an entry anchored to repos is only hinted from prompts when you work inside one of those repos; mark it `scope: global` to hint it everywhere the knowledge base applies. A single `root: ~/team-kb` line (what `codecairn root` writes) still works and acts as the fallback.

### Claude Code plugin

The plugin wires all hooks for every project and adds a skill that teaches agents the workflow (`brief` before edits, `review` before commits, `stamp --note` after re-verifying):

```
/plugin marketplace add Episkey-G/codecairn
/plugin install codecairn@codecairn
```

It needs the `codecairn` binary (above). If you already pasted `codecairn hooks --print` into a project's settings, remove those hooks there, or both will fire. If you use `hooks --print` instead, print it again after upgrading: it now includes the async `SessionStart` check and a sync `compact` hook (re-hints entries after a session is compacted).

### Codex

Run once per user after setting up your knowledge base and linking skills with `codecairn install`.

```bash
codecairn hooks install codex
```

Open `/hooks` in Codex CLI and review the four codecairn commands. [Codex requires trust](https://developers.openai.com/codex/hooks/#review-and-trust-hooks) before new or changed hooks can run. They route prompts, hint on shell and `apply_patch` activity, check freshness at session start and record sessions for `distill`. Use `codecairn doctor` to check the configuration and `/hooks` to check trust.

The command merges into `$CODEX_HOME/hooks.json` (default `~/.codex/hooks.json`), backs up an existing file before changes and skips commands already present. It leaves other hooks in place. For a single trusted project, merge the output of `codecairn hooks --print --agent codex` into its `.codex/hooks.json` instead. Installing at both scopes can trigger duplicate hints.

### Nothing needs you

`distill` turns sessions into candidate facts; `triage` (run after it by the daily job when distill is on, `triage.auto: true`) decides most of them without you:

| | What happens | Cost |
|---|---|---|
| duplicates, stale low-confidence one-offs | merged or expired (`triage.expire_days`, 14) | 0 tokens |
| the code supports an addition | appended to the entry under "补充（自动核实）" with its source | cheap model, read-only tools |
| the code supports a correction | the old sentence is replaced only if a second, independent check agrees; the old sentence stays in `log.md` | two calls |
| the code refutes it | candidate archived with the reason | one call |
| a procedure (how to test, what to do on a 401) or a tool whose code you don't have | appended only if the session it came from actually ran it and the output shows success; codecairn reads the commands and their output from the transcript itself (editing or reading a file doesn't count) and cites the command | one call |
| a runtime fact (certificate expiry, index retention, a benchmark number) | appended as "runtime state, as measured on <date>" only if a command in the source session actually printed it (`triage.runtime: merge`) | one call |
| a suggested new entry | routed to an existing entry that covers the topic (the id must exist), then verified like an addition. No fitting entry → the agent picks the pack, id (per the pack's naming), name, title and triggers and creates the entry: verified content goes in the body (`status: verified`), unverified content goes under "待核实" as a draft (`triage.new_entries: create`; `hold` to keep the old behaviour) | two more calls |
| a draft's "待核实" lines | verified one by one on later runs, before new candidates; a draft with no anchor and no known source repo is checked against the repos the rest of its pack is anchored to, and gets its anchors from the quoted files; each verified line moves into the body, and when none are left the draft becomes `verified` | one call per line |
| an addition nothing above could prove | **held**: not written and not put in front of you; low-confidence one-offs wait for another session to mention them | — |
| an entry with uncommitted edits | retried on the next run, after you commit | — |
| a contradiction the code can't settle, or quoted files with unmerged local commits | noted at the end of the entry under "有出入（待复核）" with the other claim, date, source and why it couldn't be settled; the original sentence is left as is, so whoever uses the entry sees both (`triage.conflicts: note`; `human` to put it in your inbox instead) | — |

Every write is its own commit in the knowledge base and a line in `log.md`; `codecairn triage undo <commit>` reverts any of them. The weekly digest reports what was done instead of asking.

Every automatic action has a mode: `off`, `observe` or `auto` (`triage.mode`, `reverify.mode`, `tune.mode`; triage and reverify default to their old `auto: true`, tune defaults to `auto`). In `observe` it decides as usual but only records what it would have done, with the version of its rules, in `.state/decisions.jsonl`; nothing is written and nothing is decided twice under the same rules. `codecairn decisions` (or the ui's 体检 page) lists them for you to agree or disagree with, and says when you have agreed with enough of them to switch that action to `auto`.

Usage feedback closes the loop on how entries are actually used. Every day the scheduled run records three kinds of misses in `.state/feedback.jsonl`: a prompt that should have hit an entry but didn't, a prompt that hinted the wrong entries, and an entry the agent opened that the session showed to be wrong (`incorrect`), missing something (`incomplete`) or of no use (`irrelevant`). The first two become new triggers through `tune` (still guarded by the evals.md replay and the held-out questions); the next two become candidate cards aimed at that entry, so the fix goes through triage's quote checks and lands as a revertible commit. Prompts asked in several sessions that no entry matched (`gaps`) are read once by the model together with what followed in those sessions: small talk and instructions drop off the list, answers found in the session become candidate cards for triage, and the rest stays listed as unanswered until another session asks again. The ui's 体检 page lists each case with what happened to it. Set `feedback.auto: false` to keep only the 0-token part.

Your inbox only holds what triage handed to you; candidates it hasn't reached yet are shown as "waiting for triage", not as your to-do.

Nothing is written on the model's word alone: every supported or refuted verdict must quote the code, and codecairn checks each quote verbatim against the remote main branch before acting (the model reads a snapshot of that branch, not your checkout). Archiving needs a second, independent check that the code contradicts the candidate; "not mentioned in the code" is not enough. Each write is its own commit in the knowledge base (entry + `log.md`); `codecairn triage undo <commit>` reverts it and puts the candidate back for you. Triage and re-verification stop for the day once they have spent `triage.max_usd_per_day` together (default 2 USD, 0 for no limit), counted per calendar day in the system time zone (whatever `TZ` your shell sets) over every knowledge base on this machine; the rest stays queued. The item being processed when the limit is reached is finished, so a day can end slightly over. While entries are also waiting for re-verification, triage uses at most half of the limit. The setting lives in your user config, `~/.config/codecairn/config.yml`, because it is your money and not the team's knowledge base; change it there or in the ui under 可观测性 → 沉淀与花费, which also estimates what the current backlog would cost. It replaces the per-run `triage.max_usd_per_run` in `codecairn.yml`, which no longer has any effect (`lint` points it out). There is no item limit by default; set `triage.max_items` in `codecairn.yml` to add one per run. Without it, a run also stops after 60 items that report no cost (a model without a price), because the spending limit can't catch those. When the model can't be reached (offline, signed out, quota used up), the run stops after three failed calls in a row and those items stay queued.

### Optional Git sync

Sync is **off by default**. Each clone has its own setting. In a knowledge base with a Git upstream, check the destination and review pending commits before enabling it.

```bash
codecairn sync status      # local branch, upstream and locally known ahead/behind counts
git log --oneline '@{u}..HEAD'
codecairn sync on          # enable for future successful schedule runs, no immediate upload
codecairn sync now         # push now if enabled
codecairn sync off         # disable for this clone
```

Use `codecairn --root <dir> sync status` to select a specific knowledge base. Set up tracking with Git first if needed. Enabling sync writes `codecairn.syncTarget` to local Git config and leaves the timer unchanged. To automate it, [install the daily check](#daily-check) once.

Each successful `schedule run` (including manual runs) pushes **all pending commits** on the selected branch, including earlier and manually created commits. The push uses the upstream remote's Git credentials. It never stages files, commits working changes, merges or force-pushes. Changing the branch, upstream or push URL pauses sync until the selected target matches again or you run `sync on` for the new target. If a push fails, check `codecairn schedule status`, resolve it in Git and retry with `codecairn sync now`.

### Daily check

Knowledge rots when nobody looks. One command installs a daily check with the scheduler your OS already has, the way `git maintenance start` does (launchd on macOS, a systemd user timer on Linux, cron otherwise):

```bash
codecairn schedule install --time 09:00   # claim unclaimed repos, then every registered knowledge base: fetch, check --all, lint; 0 tokens
codecairn schedule run                    # run it once now
codecairn schedule status                 # timer, and each knowledge base's last result
codecairn schedule uninstall              # removes the timer, its log and its record
codecairn schedule digest                 # send this week's digest now
```

Once a week (`--digest "fri 18:00"` by default, `--digest off` to turn it off) the same timer sends one digest notification per knowledge base: what codecairn did on its own since the last digest (merged, corrected, re-verified, archived, held back, with the cost; reverted changes don't count) including entries and packs it created, drafts it promoted and contradictions it noted; anything still left for you only appears when you turned an automatic step off (`triage.conflicts: human`, `auto_kb: off`). Clicking it opens the inbox, or the overview when nothing needs you. If the computer was off at that time, the digest goes out at the next run.

It covers every knowledge base in `~/.config/codecairn/config.yml` (knowledge bases you register later are picked up automatically), or only one with `codecairn --root <dir> schedule install`. You get a desktop notification (macOS) when an entry needs re-checking, lint finds an error or an enabled Git push fails; results land in each knowledge base's `.state/` (`last-check.txt`, `schedule-last.json`, `schedule.log`). With [terminal-notifier](https://github.com/julienXX/terminal-notifier) installed (`brew install terminal-notifier`), clicking a notification opens `codecairn ui` in Terminal on the matching page (entries to re-check, new candidates, lint); without it notifications still arrive but clicking does nothing. Add `--distill` to also extract candidate facts from new sessions every day: that calls `claude -p` (model and per-call cap from `distill:` in `codecairn.yml`), which uses your subscription quota or is billed per token on an API account.

With `--distill`, the daily run also re-verifies entries whose code changed (`reverify.auto: true`), most-used first, up to `reverify.max_items` (10) per run, before deciding whether to notify you:

| | What happens | Cost |
|---|---|---|
| the entry still holds after the change | quotes from the remote main branch are checked verbatim; if the entry's identifiers changed (CHANGED), a second prompt that sees only the diff and the quotes must agree; then the entry is re-stamped (`verified_by: agent`) | one or two calls |
| a sentence is now wrong and the code shows the right one | only that sentence is replaced: it must appear exactly once in the entry, the quotes must check out, and an independent check must agree for each edit | two calls or more |
| the quotes don't match the code | the model is asked once more for the quotes only; the verdict is dropped if they still don't match | one more call |
| the first pass can't settle it (can't tell, needs several edits, the independent check disagrees) | a stronger model (`reverify.second_model`, default `sonnet`, `""` to skip) looks again with the full diff and may edit several places; one independent check, which can read the code itself, must agree with every edit or nothing is written | about $0.5–0.9 per entry |
| the second pass can't settle it either, or the evidence is elsewhere (what is actually deployed, another repository) | left for you, and not asked again until the code changes again | – |
| stale and unused for `fresh.dormant_days` (90) | dormant: no notification, no tokens, never deleted; it wakes up the next time a hint uses it | 0 tokens |

Spending stops at `triage.max_usd_per_day` (2.0, shared with triage across all knowledge bases) and `distill.monthly_budget_usd` per month (shared with distill and triage; off by default); a second pass that would start past either limit waits. `codecairn reverify <id>` ignores the daily limit.

With `--distill` the timer fires every hour, not once a day. At the set time it does the full daily run; at the other hours it only works through queued candidates and changed entries, under the same lock as the daily run, and calls no model when nothing is queued or the day's limit is reached. Entries with uncommitted edits are left alone, without spending anything on them, until you commit. A timer installed by an older version keeps firing once a day until you run `schedule install` again.

Each write is its own commit (entry + `log.md`); `codecairn reverify undo <commit>` reverts it. Run `codecairn reverify --dry-run` to see what it would do, or `codecairn reverify <id>` for one entry. The notification then lists only what is left for you.

Between daily runs, a session-start hook (async, so it never delays the session) re-checks only the entries anchored to the current project's repositories, fetching each repository at most once per 30 minutes. When a hint then says an entry's code changed, it also says how to re-verify it (`codecairn check <id>`, then `codecairn stamp <id> --note`), so the agent fixes the one entry it is about to use and the next session gets it fresh. If an entry the session already used turns CHANGED later (long sessions span several checks), the next prompt says so once, so earlier conclusions get a second look. An agent's `stamp` commits the entry and `log.md` to the knowledge base's git, so edits made in a session don't sit uncommitted. Every new entry and verification is appended to `log.md` in the knowledge base, which lives in git, so a team sees who verified what and why.

The default setup requires only `git` at runtime.

The prompt hook keeps the first 200 characters of each prompt in the knowledge base's local `.state/route-log.jsonl` (local log, excluded from git) so that `gaps`, `tune` and `eval harvest` can work from real questions. Slash commands and very short messages are skipped; set `route.log_prompts: off` to keep no prompt text at all.

### Local memory and lookup

Keep editing and reviewing Markdown in git. The binary includes SQLite FTS5. No SQLite installation, background process, account or model is required. Run `codecairn index` after upgrading. The next lookup can also build a missing index.

From the root of this checkout, try the bundled example:

```sh
codecairn --root examples/kb index
codecairn --root examples/kb memory search "注入预算"
codecairn --root examples/kb memory read cc-hook-hot-path
# Pass a line from the search result to expand just that section.
codecairn --root examples/kb memory read cc-hook-hot-path 32
```

The generated SKILL.md directory uses short names and up to two triggers. If the complete skill would exceed 200 lines or 25 KB, the generated block switches to topic counts and lookup instructions. Text outside the generated block stays intact. Automatic hints still respect the repository scope. Manual knowledge lookup from the knowledge root covers all active packs. Retired and superseded entries are excluded. Treat conflicts and changed anchors as requests to verify the source.

The local database at `.state/index.sqlite` holds a derived index of facts and session search data. On refresh, each changed document replaces its rows. Removing the database while the CLI is idle is safe. Markdown, git history and saved handoffs remain intact. If SQLite is unavailable the ordinary hook can still use trigger and BM25 results.

For a task that spans sessions, run these commands from the same working directory with your knowledge base configured:

```sh
codecairn memory handoff "Reproduced the failure. Next check the retry deadline."
codecairn memory resume
codecairn memory history "retry"
codecairn memory handoff --clear
```

A handoff replaces the previous local note for this directory. It stays in `.state/handoffs/` until cleared. History searches only the prompt snippets and hinted IDs already in the local route log. It never opens raw transcripts. Resume shows the note and up to five recent questions. These results are for explicit local use. The prompt hook never injects history or handoffs. With `route.log_prompts: off`, history lookup removes cached question rows and returns no prompts. Keep the entire state directory private and out of version control.

### Check individual facts

Run these from the source checkout after installation. The example requires only the binary and Git.

```sh
codecairn --root examples/kb index
codecairn --root examples/kb memory facts cc-hook-hot-path
codecairn --root examples/kb memory facts cc-hook-hot-path --json
```

Your Markdown and Git commits remain authoritative. The local index records evidence identities and line hashes. A line moved within its file can be located again. Changed, ambiguous or missing evidence stops supporting that fact. A partially invalid entry loses its general summary. Independently supported facts remain available. An updated fact can be shown again in the same conversation.

- **SUPPORTED** means the evidence still matches. **LOCATED** is a navigation hint for an identifier; it does not validate a claim.
- **RESOLVED** identifies a single local literal declaration matching a competing value. The automatic resolver handles simple nonnegative decimal integers and booleans in Go constants and top-level JSON and YAML properties from explicitly named files. Multiple declarations, expressions, secrets and missing matches cannot decide which value to trust. A declaration describes the checkout, not necessarily the running service.
- **CHANGED**, **GONE**, **UNKNOWN** and **CONFLICT** require verification. Unscoped disputes remain conservative. Explicitly reading Markdown still shows the original material. Resolve changes through normal review and commit them. Indexing alone does not stamp or rewrite shared facts.

A previous local triage review can supply evidence when the exact sentence, source references and every quotation can still be located. Copies without local review logs can use explicit Markdown claims and code declarations. No new model, account, service, or migration is needed. See [how evidence is matched](spec/ENTRY-FORMAT.md#逐条事实和冲突).

### See which hints need work

Run `codecairn feedback --days 30` for local counts by entry. With prompt logging enabled, a turn is counted when one hinted entry can be matched to the recorded question, session and time. The report counts source reads and searches before the first edit, questions without those steps, and possible corrections in the next turn. Missing transcripts, interrupted turns, ambiguous multi-entry hints and sessions still within the quiet period are excluded. These counts are observational. A short answer can still be wrong.

With model review enabled, a direct hint followed by a possible correction can enter review even if the agent never opened the Markdown. This path sends only the entry and the relevant redacted exchange to the configured reviewer. It uses the existing review limit and budget. User corrections are leads. Candidates still require evidence and normal triage before shared knowledge changes. Session extraction and feedback skip claims without evidence. Local deduplication ignores surrounding whitespace and a final Chinese full stop, preserving changed amounts and exceptions for review.

### Learn settings and rules from daily changes

If you already use daily checks, no extra job or model is needed. To try it on fetched Git history, run `codecairn check --all --no-fetch`, then `codecairn memory facts <id>`. A **DISCOVERED** row shows a new or changed integer, boolean or simple Go eligibility rule and the checked revision. The previous statement keeps its own review status.

For example, a verified entry watches `plans.yml`. The next commit adds `free_trial_days: 21`. Once the checkout matches that commit, a check can supply the new value, file and line to a question naming `free_trial_days` inside the repository. A subsequent local edit stops that hint until the file matches again. This only establishes a source value. Overrides and live behavior require separate evidence.

A rule like `func CanRefund(days int, paid bool) bool { return paid && days <= 7 }` can be found by its exact name or via one matched clause explicitly citing `CanRefund` in backticks. Only short exported Go functions with a single boolean return expression over named integer or boolean parameters are eligible. Calls, global dependencies, strings, methods and multi-step branches require inspection. A discovered rule describes the function itself. Other checks at its call sites may still apply.

Discovery uses explicitly watched Go, JSON and YAML files. It is limited to simple, distinctive keys with a unique declaration in the file. It excludes common credential names and keys in `audit_ignore`. Keep sensitive files outside the watched paths. The last check is stored locally in `.state/freshness.json`. Shared Markdown stays on the existing review path.

### Repair evidence locally

Run `codecairn index` after pulling code. When an explicit claim loses its file, this command can map it to a unique committed rename with identical contents and extension. It checks the local verified revision against HEAD, then checks the bytes on disk. The prompt hook never starts Git for this. Missing Git history, duplicate destinations and edited files stay unresolved. See both paths in `memory facts` or inspect `moved_from` in JSON. Shared entries and verification commits stay unchanged.

For existing review logs, a complete single-line Go declaration can also be matched after formatting. A changed value still needs review. For a documented Go function, JSON includes the definition span and static call names when available. Simple Python, JavaScript, TypeScript and Rust function declarations provide navigation only. Use concrete relative paths in your verified anchors. There is no recursive search through wildcard directories.

### Review stale knowledge

Running `codecairn index` also creates a local snapshot in `.state/repairs.json`. Use the commands below to recalculate the suggestions against the current checkout for this project. From the knowledge root the list includes all registered projects.

```sh
codecairn memory repairs
codecairn memory repairs <id> --json
```

The first pass proposes a replacement for an isolated integer or boolean assignment in a verified note or a matching explicit claim. A second pass compares the current file with a regular blob in local Git HEAD, then checks the whole declaration independently of the original parser. This requires a local Git checkout with the relevant objects. The check never fetches remote files. Review states have specific limits.

- **CONFIRMED** means the replacement literal matches that commit. Check conditions and runtime overrides before editing.
- **LOCATION_ONLY** identifies a unique committed declaration or one line matching a pair of distinctive identifiers. Review the new signature, its behavior and the other citations.
- **REVIEW** requests manual review. This includes missing history, ambiguity, uncommitted edits, conflicts and statements with no mechanical test.

For a Go calculation followed by a branching condition on its result, the prompt can point directly at the conditional and request a check. A simple guard assigning an integer constant to an input is shown separately. A complete short return-only conditional can be provided inline. Calls, string literals and multi-step branches keep the location for a focused read. The prompt hook never reads this snapshot. No suggestion updates Markdown, creates a commit, or changes a verification stamp. Missing Git or unavailable evidence leaves the normal local search available. No additional model, services or keys are required.

### Avoiding redundant lookups

For verified entries with [claim anchors](spec/ENTRY-FORMAT.md), `codecairn index` locates unique fingerprints in the registered checkout. Before a prompt gets a code line number, the hook checks that file against its indexed SHA-256 digest. The hook can therefore provide a citable location with the relevant explanation. A local match establishes the location only. Check exceptions, changed behavior and explicit verification requests against the code. Re-index after moving code to restore line numbers.

For entries without claims, a code identifier in backticks can provide a navigation hint if it occurs on a single line across the concrete files examined. This path does not expand globs. Both paths skip files outside the registered repository, non-regular files, binary data and files over 2 MiB. No source fingerprint is copied into the hint. These checks add local file I/O and require no external service.

New A/B results track code searches (`Grep` and `Glob`) and repeated source reads with identical arguments within a single run. They exclude knowledge-pack reads and retain only the counts. Compare these metrics alongside key-point coverage, contradictions, total tokens and time.

### Optional retrieval

The default works offline. Run `codecairn index` to rebuild the local indexes. Local fallback combines BM25 section matching and FTS5 trigram matches by reciprocal rank fusion. It also covers text beyond character 6,000. Exact triggers run first. Strong local evidence can skip further searches. A hint can include the heading, source lines and one short excerpt. Point lookups can select a single clause with exceptions. A later request for the procedure can still retrieve the complete steps. When routing misses, the directory can show up to three titles once per pack per session. For missed queries, a unique documented function or a strong section match backed by current evidence can yield a direct hit. A local English-to-Chinese engineering glossary helps find relevant passages. Quoted counterexamples and sample request payloads are filtered before promotion. Relevant entries can include a checked citation and a short excerpt within the same character budget. Set `route.catalog_on_miss: off` to disable the list.

The following services are opt-in. Merge the relevant keys into the existing `route` section in your knowledge base's `codecairn.yml`.

```yaml
route:
  # embedding_model: nomic-embed-text
  # rerank_model: qwen2.5:1.5b
  # locate_model: haiku
  jev: false
```

1. **Local semantic search.** Start [Ollama](https://docs.ollama.com/api/embed) on the same machine, run `ollama pull nomic-embed-text`, uncomment `embedding_model`, then run `codecairn index`. The CLI sends section text to the loopback embed endpoint and reuses unchanged vectors in `.state/vectors.json`. Re-run index after edits. Prompt queries use the same local service only when literal matching misses. A missing service or index leaves keyword search available. Use a local model and remove the setting to disable it. No separate vector database is required.
2. **Local reranking.** With Ollama running and a local chat model installed, set `rerank_model` to its tag. When there are competing candidates, the local model selects an ID and indicates whether one entry suffices. An invalid choice or timeout preserves the local ranking. This option takes precedence over Jev for prompt ranking only.
3. **Hosted relevance checks.** Set `jev: true` and provide `CODECAIRN_JEV_API_KEY` in the environment of the process running codecairn. Never put the key in git. Without both settings, codecairn makes no Jev requests. When enabled, [TypeSafe Jev](https://docs.typesafe.ai/models) receives the prompt and short candidates for ambiguous matches, the question and gist for feedback screening, and candidate claims and entry text for distillation. Enable only for material you can send to TypeSafe. The secret filter is best effort. `log_prompts: off` controls local logs only. The fixed endpoint is `https://api.typesafe.ai/v1/systemone`. Responses are cached by request hash in `.state/jev/`. Timeouts, invalid responses and rate limits preserve the local ranking or the normal review path. Estimates use standard input pricing.
4. **Locating the original lines with a cheap model.** Set `locate_model` to a Claude alias such as `haiku` (or a configured `provider/model`). When no trigger matches, a background process sends every entry with line numbers, the previous turns and the prompt to that model (the same picker as [`codecairn recall`](#use-it-from-a-server-codecairn-recall)), which returns entry IDs and line ranges. A turn is what you asked plus the agent's last message, without the narration between tool calls, so a short follow-up can be understood. Slash commands and prompts the client sends on its own are skipped. The original lines are read from disk and added at the agent's next tool call, so the prompt itself never waits. If the agent answers without another tool call, Claude Code's Stop hook (`codecairn hook answer`) adds them before it stops and the agent checks its answer against them; this happens only for entries the session has not seen, and only in sessions someone is watching, because the caller of `claude -p` reads the last message. If the model has not finished by then, or in Codex, such an answer gets none. It replaces the keyword fallback while enabled. Entries are split into parts of at most about 110,000 characters and queried in parallel, with the entries first so repeated prompts hit the provider's prompt cache. Entry text and recent conversation leave the machine for that model's provider. Results and cost are the `locate` events in `.state/route-log.jsonl`.
5. **Inspect a hint.** From a registered source directory run `codecairn --root /path/to/kb find --context "your question"`. This includes enabled integrations and reports missing configuration. Plain `find`, `eval` and `ab hints` remain offline. Check `.state/route-log.jsonl` for the candidates, displayed IDs and optional service usage. Two independent sessions marking the same question and entry irrelevant can lower its priority among alternatives. A single vote cannot suppress the only match.

The first prompt of each session inside a registered repository (or at the project root holding one) also gets one short step-saving instruction (search narrowly, read only the lines you need, batch independent reads, stop once the evidence answers the question). It is sent once per session, so after that it sits in the cached history. On 60 real read-only questions it cut tokens by about a quarter on top of the knowledge-base hints without changing the key-point score (`codecairn ab run --steer builtin --steer-on-kb` reproduces this on your own questions). Replace it with `route.steer_file: <file>` (UTF-8, at most 4096 bytes) or turn it off with `route.steer: off`.

### Use it from a server (`codecairn recall`)

Hooks need a coding agent. A chatbot or Q&A service calls `codecairn recall` before it answers, in any language that can start a process:

```bash
echo '{"question":"and how do I undo that?","history":[{"role":"user","content":"How do I add a hook event?"},{"role":"assistant","content":"…"}]}' \
  | codecairn --root /path/to/kb recall
```

```json
{"entries":[{"id":"…","pack":"…","title":"…","path":"packs/…/references/….md","verified":true,"verified_at":"2026-12-01","freshness":"FRESH","sections":[{"start":12,"end":30,"text":"…"}]}],
 "via":"model","model":{"name":"…","secs":1.8,"usage":{}}}
```

**Who does what.** codecairn says which entries to read, which lines, and whether the code behind them has changed since they were verified. It never writes an answer. Your service owns the conversation, passes the recent turns in `history`, fetches live data, and answers. An empty `entries` means the knowledge base has nothing on this.

**How it picks.** On a question without history, a single trigger match that full-text keywords also clearly point to is returned at once. Otherwise, if `route.recall_model` is set, that model sees an outline of all entries (titles, keywords, symptoms, gist, section headings) plus the last four turns, and picks up to three. A single trigger match is never dropped: if the model picks something else, it is added last. If it fails or takes longer than `route.recall_timeout` seconds (default 15), you get the local trigger and keyword result with the reason in `error`. Without `recall_model` nothing leaves the machine.

```yaml
route:
  recall_model: small            # a name under models, or provider/model
models:
  small: {api: openai, base_url: https://llm.example.com/v1, model: your-small-model, api_key_env: LLM_API_KEY}
```

**Deploying.** Ship the static binary and a copy of the knowledge base (an empty base image is fine if it has CA certificates, which HTTPS calls to `recall_model` need; git is only needed for `check`). Run `codecairn index` once per version of the knowledge base, before serving it, and keep each version in its own writable directory. Run `check` where the source repositories are available and commit `.state/freshness.json` so the server can report freshness; an entry verified again after that check comes back with its new `verified_at` and no `freshness`. `recall` writes no prompt logs; logging is up to your service. Don't set `locate_model` for this: it delivers through the agent's next tool hook.

### Does the knowledge base help? (`codecairn ab`)

Comparing real sessions before and after installing, or prompts that used an entry against ones that didn't, compares questions of different difficulty, so it can't show what the knowledge base did. `codecairn ab` runs a controlled test instead: put real questions in `.state/ab-questions.jsonl` (one per line: `{"id":"q01","q":"…","cwd":"/path/to/repo","points":["key point", "…"]}`, local only, never committed), then `codecairn ab run`. Each question runs several times in two arms with the same model (Haiku by default), the same directory and read-only tools only, and without your settings, hooks or memory; the only difference is that one arm gets the hint the hook would inject plus read access to the packs. A judge model scores the key points without knowing the arm. The UI's 效果 page and `codecairn effect` show tool calls, code reads, time, tokens, cost and key points per arm, paired by question with a 90% interval; differences whose interval crosses zero are reported as no difference. `codecairn ab hints` prints each question's hint without calling a model. `codecairn ab run --steer builtin` (or `--steer <file>`) reuses the same questions to test a short step-saving instruction instead: both arms are identical except for that text, without the knowledge base unless you add `--steer-on-kb`, and the result goes to `.state/ab-steer-results.json` rather than the 效果 page.

Both arms receive the same step-saving instructions unless explicitly testing the instructions themselves. New results show total processed tokens including cache reads and retrieval tokens, alongside the previous answer-model count excluding cache reads. The time includes the answering CLI's reported duration and prompt retrieval. Judge calls and offline indexing are separate from the per-answer figures. The benchmark invokes Claude Code and can incur charges. Keep the question file and knowledge packs outside the source tree used for the control arm.

### Other models: DeepSeek, MiniMax, OpenAI-compatible

The agent's answering model is independent of the optional retrieval services. The default prompt and file hooks run locally.

**Set it up in the page.** `codecairn ui` has a 模型 (Models) page that works like the provider settings in Cherry Studio or LobeChat. Pick a provider on the left (DeepSeek, MiniMax international, MiniMax China, Anthropic, OpenAI, OpenRouter, Kimi, Qwen/DashScope, local Ollama) or add your own OpenAI- or Anthropic-compatible endpoint. Paste that provider's key, press 获取模型列表 (fetch models) to load the provider's own model list (`GET /v1/models`), and enable the models you want. If a provider does not list its models, type the model id. Each provider has its own key, so MiniMax's international and China sites use separate keys (`MINIMAX_API_KEY`, `MINIMAX_CN_API_KEY`), and each part of the page saves on its own. Then choose the models for distill and for `bench` at the bottom. A model is named `provider/model`, for example `deepseek/deepseek-flash` or `minimax-cn/MiniMax-M3`.

Keys go to the macOS Keychain, to the Secret Service keyring on Linux (`secret-tool`), or otherwise to `~/.config/codecairn/credentials` (mode 0600). Providers, enabled models and your choices go to `~/.config/codecairn/models.yml`. Neither is in the knowledge base, so nothing personal lands in git, and a choice made there overrides the knowledge base's `distill.model` for you only. An environment variable with the same name always wins. Like the page's other actions, editing works only when you start `codecairn ui` from your own terminal.

**Or in `codecairn.yml`**, for a choice the whole team shares:

```yaml
distill:
  model: deepseek/deepseek-flash   # provider/model, a name under models:, or a Claude alias (haiku, sonnet) that runs `claude -p`
  judge_model: sonnet      # optional: a stronger model only for "is this candidate new or does it conflict"
models:                    # optional: a named endpoint, for models not set up on the page
  qwen:
    api: openai            # openai (/chat/completions) or anthropic (/v1/messages)
    base_url: https://dashscope.aliyuncs.com/compatible-mode/v1
    model: qwen-plus
    api_key_env: DASHSCOPE_API_KEY   # keys only come from the environment; `api_key:` in a config is rejected
    json_mode: true
    price: {input: 0.4, output: 1.2}   # USD per 1M tokens, for cost reports (example numbers: use your provider's)
```

Run `codecairn models` to see providers, which keys are missing, and the names you can use. Model prices are only known for a few models (DeepSeek's and Claude Haiku's list prices when this was written); for others, add `prices:` under the provider in `models.yml`, or costs are reported as tokens only. Old names such as `deepseek` or `minimax-cn` still work and mean `deepseek/deepseek-flash` and `minimax-cn/MiniMax-M3`.

**Which model for what.** Measure it on your own knowledge base with `bench`: add a `| # | 类型 | 问题 | 条目 | 要点 |` table to a pack's `evals.md` (see [the example](examples/kb/packs/codecairn/evals.md)), then

```bash
codecairn bench --models haiku,deepseek/deepseek-flash,minimax-cn/MiniMax-M3 --baseline --out bench.md   # --judge sonnet adds model-graded scores
```

Each question gets the same context a real session gets (the hook's hint, freshness included, plus the routed entries' text). Question types: `查找` (one entry answers it), `综合` (several entries), `过期` (the entry is marked CHANGED; does the model say to re-verify?), `未覆盖` (the knowledge base has no answer; does the model admit it?). Scores are key-point matches by default (free, reproducible); `--judge` asks a model per key point. Raw results go to `.state/bench/`.

**Distill token use.** Each run sends only what is new: a session that continued since the last run sends just the new part (plus a short overlap), and a session with under 800 new characters waits for the next run. Rules and the entry catalogue sit in the system prompt, identical across calls, so providers with prefix caching (Anthropic, DeepSeek) bill them at the cache rate. Candidates are checked against their target entry in one call per entry rather than one per candidate, near-verbatim duplicates of an entry sentence are dropped without a model call, and the entry is sent without its frontmatter. `codecairn distill --dry-run` estimates the tokens before you spend them.

Development: `make check` (gofmt, vet, race-enabled tests, denylist scan). Releases: push a tag like `v0.1.0`; the release workflow builds macOS and Linux binaries (amd64, arm64) with checksums, which `scripts/install.sh` downloads.

## Learn more

- [spec/ENTRY-FORMAT.md](spec/ENTRY-FORMAT.md): the entry format, kinds, anchors, claims and naming.
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): design, data model, runtime, the maintenance pipeline (Chinese).
- [examples/kb](examples/kb): a working knowledge base about this repository.
- [plugin/skills/codecairn/SKILL.md](plugin/skills/codecairn/SKILL.md): how agents are told to use it day to day.

## Contributing

Issues and pull requests are welcome. Before sending one, run `make check` (gofmt, vet, race-enabled tests, denylist scan). Changes to routing should keep `codecairn --root examples/kb eval` passing; changes to user-visible output should keep both languages working.

## License

MIT
