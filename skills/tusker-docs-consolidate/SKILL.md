---
name: tusker-docs-consolidate
description: Consolidate a repo's scattered knowledge (agent memory, docs/, plans, architect notes, stray Markdown) into linted Tusker docs under docs/system, then turn agent memory off. Use when migrating or cleaning up a repo's docs into Tusker, or replaying the rzn knowledge consolidation in another repo.
---

# Consolidate a repo's knowledge into Tusker docs

First run: rzn backend, 8 Dec 2026 (spec: rzn `docs/system/engineering/knowledge-in-tusker.md`).
It took one Gemma question from 8 of 14 studies found, 115k tokens and 91 s to 14 of 14, 57k tokens
and 38 s. Templates, table formats and the full lesson log: [references/PLAYBOOK.md](references/PLAYBOOK.md).

## End state

- Every durable fact lives in exactly one `docs/system/<domain>/<subject>.md` with Tusker front matter
  (kind `doc` | `decision` | `proposal` | `evidence`, domain, 1–3 topics, status, read_when, skip_when).
- Each domain with results has `<domain>/findings.md` (subject `<domain>-findings`): one row per
  question, current answer with numbers, evidence links, superseded answers struck through. Every final
  evidence doc is linked from its domain's findings page.
- `tusker check --only docs` reports 0 errors; legacy files sit in a shrinking baseline.
- `docs/system/INDEX.md` and per-domain maps are generated; the pre-commit hook lints staged docs.
- `AGENTS.md` holds repo-only rules and points at the map; `CLAUDE.md` is `@AGENTS.md` plus
  Claude-only lines; agent auto-memory is off.
- The retrieval test passes.

## Phases

Run them in order. Each ends on its criterion; don't start the next until it holds.

1. **Inventory.** List every knowledge source with file counts and sizes: the agent memory folder
   (`~/.claude/projects/<repo-path-with-slashes-as-dashes>/memory/`, including `MEMORY.md`), `docs/`,
   plans and proposal folders, architect or design notes, `.tusker/knowledge/`, and every other
   tracked `*.md` outside README/CHANGELOG/AGENTS/skills (`git ls-files '*.md'`).
   *Done when* every tracked Markdown file and memory file belongs to exactly one inventory row.
2. **Config.** Write `.tusker/docs.yaml`: `home: docs/system`; 6–12 domains named for the product's
   real areas (plus `engineering`, `operations`, `product`); the closed topic list (architecture,
   performance, quality, cost, reliability, storage, security, build, deploy, agents, product, data);
   `allow_outside_home` globs for README/CHANGELOG/AGENTS/CLAUDE/SKILL/skills/fixtures/testdata;
   `raw_inline_limit_mb: 5`; `baseline: .tusker/docs-baseline.txt`. If `tusker help docs` shows a
   per-domain description field, give each domain one dense line saying what it covers and what lives
   elsewhere. Then `tusker check --only docs --init-baseline`. Ask Sarav to confirm domains and topics
   before lanes start: they freeze into every file. *Done when* lint runs with 0 errors.
3. **Triage tables.** One table per source group in `docs/system/engineering/migration/<group>.md`:
   source path, disposition (`adopt` | `merge` | `drop`), target path, kind, reason.
   Adopt = durable truth still matching the code; merge = its unique facts fold into another target;
   drop = chat narrative, dead plans, duplicates (git keeps them). Triage by folder first, file second.
   *Done when* every inventory row has a disposition.
4. **Lane contract.** Write `engineering/migration/README.md` before dispatching lanes: target shape,
   front-matter template, dispositions, and the guardrails below. Lanes are Sonnet subagents with
   disjoint source folders and disjoint target files; pin model and effort on each.
5. **Migrate and reshape.** Lanes apply their tables: `git mv` then edit to the target shape, a
   one-paragraph answer-with-numbers summary first, numbers kept exactly, dates absolute. Results
   become `evidence` docs (question, verdict, date, raw); memory rulings become `decision` docs
   (`decided_by`, `created`); runbooks stay `doc`. Raw data over 5 MB goes to object storage with the
   key in `raw`. Proposed edits to an existing target go to a staging file the integrator applies.
   *Done when* every adopt/merge row is applied and its source deleted.
6. **Findings pages.** One integrator per domain builds `findings.md` from that domain's evidence and
   staging files. *Done when* lint reports no unlinked final evidence.
7. **Lint, links, map, hook.** Fix dangling links (sweep with the old→new path map from the tables),
   `tusker check --only docs --update-baseline` to shrink the baseline, `tusker docs map`,
   `tusker hooks install`. *Done when* the full check is 0 errors and a test commit of one doc passes
   the hook.
8. **Bootstrap trim.** Rewrite `AGENTS.md` to repo-only rules (workbench, builds, one line per standing
   ruling linking its decision doc, a read-before-you-act table, the generated Tusker block); move
   runbook detail into docs or skills; cut behaviour coaching aimed at older models. `CLAUDE.md` becomes
   `@AGENTS.md` plus Claude-only lines. Cross-repo rules belong in the global file
   (`~/.claude/CLAUDE.md`, symlinked as `~/.codex/AGENTS.md` and `~/.gemini/GEMINI.md`), never here.
   Show Sarav the draft in BrainDump (`bd <file>`) before replacing.
9. **Memory off.** Once every memory file is adopted, merged or dropped in the memory table, commit
   `"autoMemoryEnabled": false` in the repo's `.claude/settings.json`. Leave the memory folder on disk.
10. **Retrieval test.** Write 10 fixed questions spanning domains with ground-truth answers
    (`scripts/knowledge_retrieval/questions.yaml`). A fresh Sonnet subagent restricted to `tusker`
    commands and the files they name answers each; record tokens, seconds and recall per question.
    *Pass:* at least 9 of 10 complete and correct, no stale fact stated as current, median under
    40k tokens and 60 s. Record the run as an evidence doc in `engineering`.

## Guardrails (each one cost an hour on 8 Dec)

- **Shared index.** Lanes share one git index: commit with explicit paths only
  (`git add <files> && git commit -m ... -- <files>`). `git add <dir>`, `-A` and `stash` swept other
  lanes' staged files into the wrong commits.
- **Disk.** Check `df -h /` before heavy steps and in every lane brief. Lint and edit in place; a lane
  that copied the tree to `/tmp` filled the disk and broke every other lane.
- **Config files are the integrator's.** A lane overwrote `docs.yaml`; lanes touch only their target
  docs. Lanes leave `INDEX.md` and the baseline to the integrator.
- **Hooks stay in the repo.** Check `git config core.hooksPath` before `tusker hooks install`; an old
  build once wrote the hook into the global `~/.git-hooks`. Never `git init` inside the repo or a
  symlink farm: it set `core.worktree` in the repo config.
- **Subjects are unique repo-wide.** Findings pages are `findings.md` with subject `<domain>-findings`.
- **Moves lose the baseline.** A moved legacy file is no longer exempt: reshape it fully when you move it.
- **Scratch is disposable.** Never link `.tusker/scratch/...` from a doc; `tusker gc` deletes it and the
  link dangles. Move the artifact into the evidence doc's raw folder first.
- **Heavy test suites queue.** Wrap them in a host lock (`lockf /tmp/<repo>-test.lock go test ...`), run
  the package you touched during work and the full suite once at the end.
- **Git rules.** Merge to local `main` freely; ask Sarav before every push; no AI attribution in
  commits, PRs or tags; never delete a branch or ref without his OK.
