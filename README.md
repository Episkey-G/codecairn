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

**codecairn gives coding agents the things they cannot work out by reading the code**: troubleshooting SOPs, flow maps across services, pitfalls and invariants, change recipes. Each entry says which code it is about and which commit it was verified against. It shows up on its own when the agent touches that code, and when the code moves, codecairn says exactly which claim to re-check. Plain Markdown in git: no server, no database, no embeddings, no model on the hot path.

| Part | What it does | You use it when |
|---|---|---|
| **Entries** | Markdown with anchors (repo, paths, line fingerprints) and the commit each was verified against | you want knowledge that is reviewed like code and travels with the team |
| **Hooks** | route prompts and file reads to the right entry in ~10 ms, without calling a model | you want the agent to see the pitfall *before* it edits the file |
| **Maintenance** | daily check against `origin/main`; optional AI triage and re-verification, each write quoted against the code and revertible | you want the knowledge to stay true without babysitting it |

<p align="center">
  <img src="docs/assets/workflow.svg" width="900" alt="How codecairn works: code repos and agent sessions feed knowledge packs in git; hooks deliver the right entry to the agent">
</p>

## How it works

### Knowledge anchored to code

An entry is a Markdown file with frontmatter. Its anchors say which repository, paths and even which single lines of code it is about, and `verified` records the `origin/main` commit it was checked against, per repository. One entry can span several repositories, which is how a request path through a set of microservices gets written down once.

<p align="center">
  <img src="docs/assets/ui-anchors.png" width="860" alt="An entry's anchors and freshness in codecairn ui">
  <br><sub>An entry's claims, each pinned to a unique line of code, with the commit it was verified at.</sub>
</p>

### Knows when it's stale, claim by claim

`codecairn check` asks git what moved since each entry was verified, then looks for every claim's fingerprint line. A commit that only touched the file is TOUCHED and raises no alert; a claim whose line disappeared is CHANGED, and the output names the claim and the diff to read. Nothing that can't be checked is ever reported fresh.

<p align="center">
  <img src="docs/assets/freshness.svg" width="900" alt="Freshness states: FRESH, TOUCHED, CHANGED, GONE, UNKNOWN">
</p>

### Shows up where the work is

Hooks run on every prompt and every file the agent reads, edits or greps, in about 10 ms and without calling a model. They match symptoms, error codes, trigger phrases (mixed Chinese and English included) and paths, and inject one line per entry with its freshness and a short gist. If nothing matches but the session is inside an anchored repository, the agent gets the pack's entry list once, so it can pick an entry asked about in other words.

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
  <img src="docs/assets/ui-entries.png" width="860" alt="codecairn ui: entries with freshness and gists">
  <br><sub><code>codecairn ui</code>: a local page (no server, no database) to browse packs, freshness, history and usage.</sub>
</p>

## Why codecairn?

- **Verified against a commit, per repository.** "Is this still true?" becomes a `git log`, not a guess.
- **Stale at the level of a claim.** TOUCHED vs CHANGED keeps alerts rare and precise, so people keep reading them.
- **Delivered at the moment of need.** Prompt and file hooks, ~10 ms, no model call, explainable scores.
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
| **Codex** | merge `codecairn hooks --print --agent codex` into `~/.codex/hooks.json`, then trust it with `/hooks` | [Codex](#codex) |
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
- *Codex*: merge the output of `codecairn hooks --print --agent codex` into `~/.codex/hooks.json`, then ask the user to trust it once with `/hooks` inside Codex.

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
codecairn brief <path…>          before changing code: change recipes, pitfalls and invariants for that area, with freshness
codecairn review [--base REF]    before committing: entries your diff touches, invariants as a checklist,
                                 entries to re-verify, and changed files no knowledge covers yet
                                 (--strict: exit 3 if your diff changed what an entry relies on; for pre-push/CI)
codecairn eval [pack…]           offline routing replay: run each pack's evals.md questions (and holdout.md) through the
                                 model-free router; exit 1 on any miss. Run it before and after tuning
codecairn eval harvest [--write] real prompts as held-out questions: a fixed fifth of logged prompts (by hash) where the
                                 agent then opened an entry go to the pack's holdout.md; `tune` never learns from them
codecairn gaps [--days N]        knowledge gaps, 0 tokens, local logs only: prompts asked in several sessions that no entry
                                 matched, prompts after which the agent found an entry by itself (routing gaps), troubleshooting
                                 entries many sessions keep coming back to (recurring problem), and new topics triage had no
                                 entry for; `gaps draft <key> <pack>/<id> --kind K` turns one into a draft entry
codecairn tune [--write]         add triggers from real prompts, 0 tokens: when several sessions asked something that matched
                                 nothing and then opened the same entry, propose a phrase from their prompts; only proposed if
                                 the evals.md replay loses nothing. --write commits each one (`tune undo <commit>`)
codecairn feedback [--review]    usage feedback: when the knowledge base wasn't used well, and what was done about it.
                                 0 tokens: a prompt that matched nothing after which the agent opened an entry or read code
                                 an entry covers (should have used it), or a prompt whose hinted entries were all ignored for
                                 another one (wrong entry); both feed `tune`. --review (daily run, `feedback.auto`, at most
                                 `feedback.max_items` 10, counts toward the monthly budget) has the model read each finished
                                 session next to the entries it opened: wrong or missing points become a candidate card that
                                 triage verifies against the code and writes like any other (revertible commit)
codecairn decisions              autonomy per action: triage, reverify and tune each run `off`, `observe` (record what it
                                 would do, change nothing) or `auto` (`<action>.mode` in codecairn.yml); mark observed
                                 decisions `agree` / `disagree`, and switch to auto once you agree with enough of them
codecairn doctor                 self-check: binary, git, which knowledge base this directory uses, repos (missing, no remote,
                                 shallow), route table, hook activity and errors, model keys, Claude Code plugin vs settings
                                 hooks firing twice, Codex hooks, the daily timer
codecairn lint                   model-free structural check: unregistered repos, duplicate ids, dangling
                                 `supersedes` and links, stale SKILL.md index, entries nothing can ever hint
codecairn schedule install       daily `check --all` + `lint` via launchd / systemd / cron (`--time HH:MM`,
                                 `--distill` to also extract candidates, which costs tokens); `status`,
                                 `uninstall`, `run` (what the timer calls, also handy by hand)
codecairn claim [DIR --to KB | --ignore | --auto]   repositories you worked in that no knowledge base claims yet;
                                 assign one to a knowledge base or ignore it; --auto does what the daily run does
codecairn install                link packs into agent skill dirs; generate fallback path rules
codecairn hook <kind>            hook entry point (prompt / tool / stop / instructions)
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

Codex runs the same hooks (prompt routing, hints when a command or `apply_patch` touches anchored code, the session-start
check, capture for `distill`). Print the snippet, merge it into `~/.codex/hooks.json` (or a trusted project's
`.codex/hooks.json`), then trust it once with `/hooks` inside Codex:

```bash
codecairn hooks --print --agent codex
codecairn doctor        # checks both agents' hooks, and that Codex's carry --agent codex
```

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
| a draft's "待核实" lines | verified one by one on later runs like additions; each verified line moves into the body, and when none are left the draft becomes `verified` | one call per line |
| an addition nothing above could prove | **held**: not written and not put in front of you; low-confidence one-offs wait for another session to mention them | — |
| an entry with uncommitted edits | retried on the next run, after you commit | — |
| a contradiction the code can't settle, or quoted files with unmerged local commits | noted at the end of the entry under "有出入（待复核）" with the other claim, date, source and why it couldn't be settled; the original sentence is left as is, so whoever uses the entry sees both (`triage.conflicts: note`; `human` to put it in your inbox instead) | — |

Every write is its own commit in the knowledge base and a line in `log.md`; `codecairn triage undo <commit>` reverts any of them. The weekly digest reports what was done instead of asking.

Every automatic action has a mode: `off`, `observe` or `auto` (`triage.mode`, `reverify.mode`, `tune.mode`; triage and reverify default to their old `auto: true`, tune defaults to `auto`). In `observe` it decides as usual but only records what it would have done, with the version of its rules, in `.state/decisions.jsonl`; nothing is written and nothing is decided twice under the same rules. `codecairn decisions` (or the ui's 体检 page) lists them for you to agree or disagree with, and says when you have agreed with enough of them to switch that action to `auto`.

Usage feedback closes the loop on how entries are actually used. Every day the scheduled run records three kinds of misses in `.state/feedback.jsonl`: a prompt that should have hit an entry but didn't, a prompt that hinted the wrong entries, and an entry the agent opened that the session showed to be wrong (`incorrect`), missing something (`incomplete`) or of no use (`irrelevant`). The first two become new triggers through `tune` (still guarded by the evals.md replay and the held-out questions); the next two become candidate cards aimed at that entry, so the fix goes through triage's quote checks and lands as a revertible commit. The ui's 体检 page lists each case with what happened to it. Set `feedback.auto: false` to keep only the 0-token part.

Your inbox only holds what triage handed to you; candidates it hasn't reached yet are shown as "waiting for triage", not as your to-do.

Nothing is written on the model's word alone: every supported or refuted verdict must quote the code, and codecairn checks each quote verbatim against the remote main branch before acting (the model reads a snapshot of that branch, not your checkout). Archiving needs a second, independent check that the code contradicts the candidate; "not mentioned in the code" is not enough. Each write is its own commit in the knowledge base (entry + `log.md`); `codecairn triage undo <commit>` reverts it and puts the candidate back for you. Limits: `triage.max_items` per run (60) and `triage.max_usd_per_run` (1.0).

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

It covers every knowledge base in `~/.config/codecairn/config.yml` (knowledge bases you register later are picked up automatically), or only one with `codecairn --root <dir> schedule install`. You get a desktop notification (macOS) only when an entry needs re-checking or lint finds an error; results land in each knowledge base's `.state/` (`last-check.txt`, `schedule-last.json`, `schedule.log`). With [terminal-notifier](https://github.com/julienXX/terminal-notifier) installed (`brew install terminal-notifier`), clicking a notification opens `codecairn ui` in Terminal on the matching page (entries to re-check, new candidates, lint); without it notifications still arrive but clicking does nothing. Add `--distill` to also extract candidate facts from new sessions every day: that calls `claude -p` (model and per-call cap from `distill:` in `codecairn.yml`), which uses your subscription quota or is billed per token on an API account.

With `--distill`, the daily run also re-verifies entries whose code changed (`reverify.auto: true`), most-used first, up to `reverify.max_items` (10) per run, before deciding whether to notify you:

| | What happens | Cost |
|---|---|---|
| the entry still holds after the change | quotes from the remote main branch are checked verbatim; if the entry's identifiers changed (CHANGED), a second prompt that sees only the diff and the quotes must agree; then the entry is re-stamped (`verified_by: agent`) | one or two calls |
| a sentence is now wrong and the code shows the right one | only that sentence is replaced: it must appear exactly once in the entry, the quotes must check out, and an independent check must agree for each edit | two calls or more |
| the model can't tell, the change needs a rewrite, or the evidence is elsewhere | left for you, and not asked again until the code changes again | one call |
| stale and unused for `fresh.dormant_days` (90) | dormant: no notification, no tokens, never deleted; it wakes up the next time a hint uses it | 0 tokens |

Each write is its own commit (entry + `log.md`); `codecairn reverify undo <commit>` reverts it. Run `codecairn reverify --dry-run` to see what it would do, or `codecairn reverify <id>` for one entry. The notification then lists only what is left for you.

Between daily runs, a session-start hook (async, so it never delays the session) re-checks only the entries anchored to the current project's repositories, fetching each repository at most once per 30 minutes. When a hint then says an entry's code changed, it also says how to re-verify it (`codecairn check <id>`, then `codecairn stamp <id> --note`), so the agent fixes the one entry it is about to use and the next session gets it fresh. If an entry the session already used turns CHANGED later (long sessions span several checks), the next prompt says so once, so earlier conclusions get a second look. An agent's `stamp` commits the entry and `log.md` to the knowledge base's git, so edits made in a session don't sit uncommitted. Every new entry and verification is appended to `log.md` in the knowledge base, which lives in git, so a team sees who verified what and why.

The only runtime requirement is `git`. Hooks run in about 10 ms.

The prompt hook keeps the first 200 characters of each prompt in the knowledge base's local `.state/route-log.jsonl` (never committed, never sent anywhere) so that `gaps`, `tune` and `eval harvest` can work from real questions. Slash commands and very short messages are skipped; set `route.log_prompts: off` to keep no prompt text at all.

When a prompt matches no entry by its wording and the session is inside (or at the root holding) a repository a pack is anchored to, the hook gives the agent that pack's entry list once per session, so the agent itself, already a model, can pick an entry asked about in other words ("refund stuck" for an entry titled "payment reconciliation job"). No model is called on the hook path. Set `route.catalog_on_miss: off` to turn it off.

Before that, one more model-free try runs when the prompt matches nothing by its triggers, symptoms or title: a strict BM25 keyword search over titles, triggers, symptoms and entry bodies. It only offers entries not yet hinted in the session, and the route log marks those hints with `via: bm25`. Replaying 30 days of real prompts (771 prompts, 62 sessions), it raised the share of turns where the entry the agent went on to open was hinted from 11.8% to 22.4%, at the cost of an extra hint on about 11% of prompts that needed none. Tune it with `route.bm25_min` (default 12; 15 is quieter) and `route.bm25_min_terms`, or turn it off with `route.bm25: off`.

The first prompt of each session inside a registered repository (or at the project root holding one) also gets one short step-saving instruction (search narrowly, read only the lines you need, batch independent reads, stop once the evidence answers the question). It is sent once per session, so after that it sits in the cached history. On 60 real read-only questions it cut tokens by about a quarter on top of the knowledge-base hints without changing the key-point score (`codecairn ab run --steer builtin --steer-on-kb` reproduces this on your own questions). Replace it with `route.steer_file: <file>` (UTF-8, at most 4096 bytes) or turn it off with `route.steer: off`.

### Does the knowledge base help? (`codecairn ab`)

Comparing real sessions before and after installing, or prompts that used an entry against ones that didn't, compares questions of different difficulty, so it can't show what the knowledge base did. `codecairn ab` runs a controlled test instead: put real questions in `.state/ab-questions.jsonl` (one per line: `{"id":"q01","q":"…","cwd":"/path/to/repo","points":["key point", "…"]}`, local only, never committed), then `codecairn ab run`. Each question runs several times in two arms with the same model (Haiku by default), the same directory and read-only tools only, and without your settings, hooks or memory; the only difference is that one arm gets the hint the hook would inject plus read access to the packs. A judge model scores the key points without knowing the arm. The UI's 效果 page and `codecairn effect` show tool calls, code reads, time, tokens, cost and key points per arm, paired by question with a 90% interval; differences whose interval crosses zero are reported as no difference. `codecairn ab hints` prints each question's hint without calling a model. `codecairn ab run --steer builtin` (or `--steer <file>`) reuses the same questions to test a short step-saving instruction instead: both arms are identical except for that text, without the knowledge base unless you add `--steer-on-kb`, and the result goes to `.state/ab-steer-results.json` rather than the 效果 page.

### Other models: DeepSeek, MiniMax, OpenAI-compatible

Hooks never call a model, so they work the same whichever model your agent runs on (including Claude Code pointed at DeepSeek's or MiniMax's Anthropic-compatible endpoint). Only `distill` and `bench` call a model.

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
