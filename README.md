# codecairn

**Verified, code-anchored engineering knowledge for AI coding agents.**

Every entry says which code it is about and which commit it was verified against. It shows up when the agent touches that code, and when the code moves, `codecairn check` tells you exactly what to re-check. Plain Markdown in git: no server, no database, no embeddings, no model on the hot path.

> Status: pre-alpha. The engine is being extracted from a private prototype that has run daily on two internal systems for two months (~430 agent sessions). Interfaces will change. 中文设计文档见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。

## Why not a memory tool?

Memory tools (claude-mem, PowerContext, built-in auto memory) remember *what happened* in conversations and recall it by similarity. codecairn keeps *what is true about the code*: troubleshooting SOPs, flow maps, pitfalls and invariants, change recipes. These are things an agent cannot re-derive by reading code, and they silently rot when the code changes.

| | Memory tools | codecairn |
|---|---|---|
| A unit of knowledge is about | a conversation | anchors: repo, paths, (soon) symbols and line fingerprints |
| Staleness | time decay or model reconciliation | `git log <verified>..origin/main -- <watched paths>`, per repo |
| Delivery | similarity recall per prompt | prompt routing **and** file context when the agent reads, edits or greps anchored code |
| Who can write | the model, auto-accepted | the agent re-verifies against the diff and stamps with a written note; logged, reversible in git; optional human confirmation (`stamp.mode: human`) |
| Infrastructure | daemon or server, DB, often embeddings | git and one static binary |

Use both: memory for the journey, codecairn for the verified conclusions. See [docs/PRIOR-ART.md](docs/PRIOR-ART.md) for a source-level comparison with 13 related projects.

## Try it on this repo

`examples/kb` is a real knowledge base about codecairn itself, anchored to this repository's code (it is also what we use while developing codecairn):

```bash
make install
codecairn --root examples/kb check --all --no-fetch      # 5 entries, freshness per anchored claim
codecairn --root examples/kb find "想加一个新的 hook 事件"   # model-free routing, with the reasons
codecairn --root examples/kb brief codecairn:internal/match
codecairn --root examples/kb review --repo codecairn     # your uncommitted changes → invariants checklist
codecairn --root examples/kb eval                        # offline routing replay
```

## What an entry looks like

Full format: [spec/ENTRY-FORMAT.md](spec/ENTRY-FORMAT.md).

```yaml
---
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
codecairn new P/ID --kind K --repo R --path GLOB   entry template for a kind, `verified` filled from origin/main
codecairn check --all            FRESH / TOUCHED / CHANGED / GONE / UNKNOWN per entry, with the exact diff to read.
                                 TOUCHED = commits touched watched files, but the entry's fingerprints / mentioned
                                 identifiers are untouched: probably still true, no alert
codecairn stamp <id> --note "…"   agent re-verified an entry: move it to the current commits, log the note as evidence
                                 (stamp.mode: human → only a proposal, which a human confirms with `confirm`)
codecairn confirm [id…]          human mode only: review proposals in a terminal and confirm them
codecairn fingerprint repo:path "text"   check a line can serve as a claim fingerprint (unique at origin/main)
codecairn find "<symptom>"       model-free, explainable routing
codecairn brief <path…>          before changing code: change recipes, pitfalls and invariants for that area, with freshness
codecairn review [--base REF]    before committing: entries your diff touches, invariants as a checklist,
                                 entries to re-verify, and changed files no knowledge covers yet
                                 (--strict: exit 3 if your diff changed what an entry relies on; for pre-push/CI)
codecairn eval [pack…]           offline routing replay: run each pack's evals.md questions through the
                                 model-free router; exit 1 on any miss. Run it before and after tuning
codecairn install                link packs into agent skill dirs; generate fallback path rules
codecairn hook <kind>            hook entry point (prompt / tool / stop / instructions)
codecairn hooks --print          print the Claude Code hooks snippet
codecairn distill                cheap-model extraction of candidate facts into an inbox (never edits packs)
codecairn inbox                  review candidates
codecairn report                 how sessions used the knowledge, and hint efficacy: hinted → opened,
                                 hinted but never opened (noisy triggers), opened without a hint (routing gaps)
codecairn status [--html --open] one view of everything: entries by pack / kind / status, freshness, what needs
                                 review, and the pipeline (captured → distilled → candidates → proposals).
                                 --html writes a searchable local page to state/status.html (mode 0600, never uploaded)
```

## Install and start a knowledge base

```bash
git clone https://github.com/Episkey-G/codecairn && cd codecairn
make install                                   # ~/.local/bin/codecairn, a single static binary

codecairn init ~/team-kb --pack payments       # config, repo registry, first pack, eval template, .gitignore
echo "payments-api = ~/code/payments-api" >> ~/team-kb/repos.conf
codecairn --root ~/team-kb new payments/refund-idempotency \
    --kind pitfall --repo payments-api --path internal/refund/**   # entry template, `verified` filled in
codecairn root ~/team-kb                       # default knowledge base for hooks
codecairn install                              # link packs into agent skill dirs
codecairn hooks --print                        # paste into your project's .claude/settings.local.json
```

### Claude Code plugin

The plugin wires all hooks for every project and adds a skill that teaches agents the workflow (`brief` before edits, `review` before commits, `stamp --note` after re-verifying):

```
/plugin marketplace add Episkey-G/codecairn
/plugin install codecairn@codecairn
```

It needs the `codecairn` binary (above). If you already pasted `codecairn hooks --print` into a project's settings, remove those hooks there, or both will fire.

The only runtime requirement is `git`. Hooks run in about 10 ms.

Development: `make check` (gofmt, vet, race-enabled tests, denylist scan).

## License

MIT
