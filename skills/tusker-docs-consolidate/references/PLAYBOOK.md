# Playbook detail: templates, formats and the 8 Dec lesson log

Read when a phase in `SKILL.md` needs its exact format, or when briefing a lane.

## Front matter

```yaml
---
kind: evidence            # doc | decision | proposal | evidence
subject: gemma-512-4bit-index-20261127   # = file name; unique across docs/system
domain: knowledge-indexing
topics: [quality, performance, storage]  # 1-3 from the closed list
status: final             # doc: current|superseded; decision: proposed|accepted|superseded;
                          # proposal: proposed|accepted|implemented|superseded; evidence: final|superseded
keywords: [EmbeddingGemma, IVF_RQ, 4-bit]
read_when: "One line: the situation in which an agent should open this."
skip_when: "One line: when not to, naming the doc to read instead."
created: 2026-11-27
# evidence only
question: "What does 512 dims at 4-bit cost in nDCG@10?"
verdict: "768 at 4-bit matches today at a quarter of hot bytes; 512 about -1."
date: 2026-11-27
raw: [docs/system/knowledge-indexing/evidence/gemma-512-4bit-index-20261127/]
# decision only
decided_by: Sarav
# superseded only
superseded_by: <subject>
---
```

Body: one paragraph with the answer and its numbers, then detail. Keep tables and numbers exactly.

## Triage table

```markdown
| Source | Disposition | Target | Kind | Reason |
|---|---|---|---|---|
| docs/plans/gemma-int8/ | adopt | knowledge-indexing/gemma-512-int8-q32-20261117.md | evidence | final result, numbers |
| memory/feedback_push_rule.md | merge | engineering/agents-commits-and-git.md | decision | ruling, same subject |
| docs/plans/old-spike/ | drop | — | — | superseded by X, git keeps it |
```

Memory files map mostly to `decision` docs grouped by subject (rzn produced 15: commits-and-git,
model-routing, subagent-lanes, cloud-boxes, build-cache-and-disk, data-safety, ...) plus a few
runbooks of gotchas, and one `agent-rulings-index` doc listing them.

## Findings page row

```markdown
| Question | Current answer | Evidence | Superseded or overtaken |
|---|---|---|---|
| Index bits | 4-bit index-only matches quality at a quarter of hot bytes; p50 8.7 vs 12.0 ms. | [[gemma-512-4bit-index-20261127]] | ~~"4-bit is twice as slow"~~ contradicted by [[gemma-4bit-load-20261127]] |
```

Keep findings pages under ~30 KB; split by question family before they grow past that, because an
agent reads the whole page on every hit.

## Lane brief checklist

Every lane brief names: its source folders and target files (disjoint from every other lane); the
lane contract path; model and effort; explicit-path commits; `df -h /` before starting; no tree
copies; no edits to `docs.yaml`, `INDEX.md` or the baseline; scratch only in
`.tusker/scratch/<lane>/`; report = rows applied, files deleted, commits.

## Retrieval test format

```yaml
- id: q01
  domain: knowledge-indexing
  question: "Which Gemma embedding studies ran at which dimensions and quantization levels?"
  must_include: [gemma-512-4bit-index-20261127, gemma-512-int8-q32-20261117]
  stale_traps: ["4-bit is twice as slow"]
```

The answering agent gets only: "Answer using `tusker docs find`, `docs/system/INDEX.md` and the files
they name." Record total tokens, wall seconds, tool calls, recall against `must_include`, and any
stale trap stated as current.

## Lesson log (rzn, 8 Dec 2026)

| What happened | Rule it produced |
|---|---|
| Lanes ran `git add docs/system`; one lane's commit carried another's staged files; one soft reset to untangle | Explicit-path commits only |
| A reshape lane copied `docs/system` (248 MB) to `/tmp`; free space hit 140 MB, every lane got ENOSPC | `df` in every brief; never copy trees |
| `tusker hooks install` wrote to the global `~/.git-hooks/pre-commit` | Check `core.hooksPath`; current Tusker refuses outside-repo targets without `--force` |
| A lane ran `git init` in a symlink farm; the repo config gained `core.worktree` | Never `git init` under the repo |
| A lane overwrote `.tusker/docs.yaml` | Config belongs to the integrator |
| Subject `findings` collided across domains | `<domain>-findings` |
| Moved legacy files lost their baseline exemption and failed lint | Reshape fully on move |
| 16 dangling links after reshape | Sweep links with the old→new path map before the final lint |
| 124 docs linked into scratch that gc had deleted | Scratch links fail lint; move artifacts first |
| `go test ./...` on Tusker took 12–17 min and froze the Mac | Host lock; package tests during work, full suite once |
| `AGENTS.md` grew to 28.6 KB of coaching and runbooks; global files disagreed on push | Repo-only `AGENTS.md`; one global file symlinked for every harness |

## Candidate repos

By memory size on 8 Dec: `guppie/cinta` (130 memory files), `hq` (67), `rznlocal` (49),
`rzn-browser` (42), `rznapp` (34), `tusker` (28), `CarelessWhisper` (21), `construction` (13).
