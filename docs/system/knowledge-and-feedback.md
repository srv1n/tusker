---
title: "Knowledge and feedback"
subject: knowledge-and-feedback
part_of: overview
status: canonical
describes: [internal/docgraph, cmd/tusker/docs_cmd.go, cmd/tusker/v7_feedback_cmd.go, cmd/tusker/v7_domain_cmd.go]
read_when: "Finding current documentation or recording product friction."
skip_when: "Reading task execution logs or checking a worker lease."
---
<!-- docs-check: ignore-path docs/system/decisions/ -->

# Knowledge and feedback

Tusker has two current knowledge sets. They have different readers.

## Project canon

`.tusker/knowledge/domains/project/CANON.md` stores durable facts about this
repository. Its `INDEX.md` routes a task agent to the narrowest current file.
Do not put task progress, proof logs, attempts, or generated output in canon.

## System documents

`docs/system/` explains current product behavior. Use
`tusker list docs --grep <query>` before you add a page. Update the existing subject
when it already owns the answer.

The managed document corpus has one placement rule. Current chapters live
in `docs/system/` (per domain under `docs/system/domains/<domain>/`), change
specifications in `docs/system/proposals/`, and product decisions in
`docs/system/decisions/`. `.tusker/` holds tracker state and thin pointers
only. Legacy `.tusker/specs/` paths still resolve during transition; all new
knowledge writes use `docs/system/`. A subject is the document's stable
identity across moves, while its path is the stable file link. New documents
declare `kind: doc | proposal | decision` (`--kind spec` stays accepted as
the spelling for proposal). Lifecycle is kind-specific and separate from
`code_conformance`: acceptance records intent, not implementation proof.
Product decisions move to documentation; work and lifecycle decisions stay
with the tracker. Preserve source material outside these roots until a
reviewed migration gives it one current owner; an intake copy is not a
governing spec.

Search includes `read_when` metadata. Results expose both `read_when` and
`skip_when` so readers can choose the right page without opening every body.
Every managed document except a forwarding stub must carry both lines;
`tusker check --only docs` fails without them and `tusker new doc` requires
`--read-when` and `--skip-when`.
Skip guidance does not count as a positive search match.

Search resolves superseded subjects forward and reports the historical subject
that led there. It does not list the entire corpus. `tusker check --fix` and the
document detail route use the same subject/path resolver, so semantic links and
backlinks point at the files that actually exist. A spec's `sources` may point
to a managed document and appears as a `source` edge; external source records
remain provenance without becoming governing documents.

Agents can use `tusker list docs --dir` for one bounded folder level, `tusker docs
read` for one document or exact Markdown section, and `tusker docs backlinks`
for incoming relationships. `tusker check --only docs` reports metadata and managed
link defects with repair guidance. These reads do not write the corpus; use
`tusker new doc --print` to inspect a validated scaffold before creating a
file.

`tusker check --fix` builds `docs/system/INDEX.md`, `docs/system/graph.json`, and
the graph block in the overview. Do not edit those outputs by hand.

Use `aliases` in front matter when a preserved document has older wiki-link
names. Tusker resolves a unique alias to its canonical subject. It leaves a
duplicate alias unresolved.

A document is verified only when `last_verified` contains a date and the Git
commit that was checked. A date alone is not a verification stamp.

## Feedback

Feedback is an observation. It is not a task. `tusker feedback add` records the
observation. A person can review it and create tracked work with `tusker new task`.

`tusker feedback candidates [--repo <path[,path...]>] [--since YYYY-MM-DD]
[--threshold 3] [--json]` groups recurring observations from distinct source
notes. The threshold must be a positive integer and defaults to three. Repeated
references to the same source note do not increase recurrence. Repository scope
and the optional date filter apply before grouping. Candidates is read-only: it
creates no note, task, promotion, or output file.

`tusker feedback digest --since YYYY-MM-DD` summarizes notes; `--write` explicitly
writes a digest. The public feedback commands include `add`, `candidates`, `digest`, and
`improvement add|update|list`. Signals and automatic promotion are not public
feedback commands.

## Language

- Use one idea in one sentence.
- Use active voice.
- Name the actor.
- Use one term for one idea.
- Keep exact paths, commands, states, and numbers.
- Lead with the reader's outcome. State the expected result and failure path.
- Preserve negation, permission boundaries, uncertainty, and decision links.
- Use an available external writing method when requested or installed; otherwise
  these local requirements still apply.

## Code sources

- `cmd/tusker/v7_domain_cmd.go`
- `cmd/tusker/v7_feedback_cmd.go`
- `cmd/tusker/docs_cmd.go`
- `internal/docgraph/`
- `.tusker/SKILL.md`

## Improvement proposals

`tusker feedback improvement add --file proposal.json` stores an explicit
proposal as an ordinary note under `.tusker/feedback/improvements/`. It does not count
as a recurring observation. `tusker feedback improvement list` reads the selected
project's proposals without writing. The proposal ID derives from its canonical
repository path and normalized `groupKey`; renaming the topic preserves identity,
and importing the same group again refuses rather than replacing reviewed text.

Input JSON names `groupKey`, `topic`, `problem`, `examples`, `uncertainties`,
`expectedImpact`, `smallestChange`, `scope`, `qualityGuardrail`, `measurementPlan`,
and `sources` (`kind: note|signal|evaluation`, `ref`). Note references are vault
relative. Signal and evaluation references identify their existing artifacts;
this path does not rerun evaluators or infer findings from those artifacts.
Fewer than three unique source notes requires `singleIssueReason`, explaining
why explicit review is warranted. Missing notes remain cited and are marked
missing on read. Source changes never regenerate reviewed proposal text.

To edit, retain the ID's `groupKey` and supply the current `revision` from list:
`tusker feedback improvement update <id> --file proposal.json`. Stale revisions
refuse. JSON preserves independent evidence:

- `review.decision`: `pending|accepted|rejected|deferred`. A non-pending decision
  requires `actor`, `time`, and `reason`.
- Optional `application`: `reference` (task, commit, or config), `actor`, and
  `time`. Accepting leaves this absent until someone records evidence.
- `measurement.outcome`: `not_measured|improved|regressed|inconclusive`.
  Any measured outcome requires `report`, `rubric`, and `cohort` references.
  Applying a change does not supply those findings.

The project Ops Improvements panel supports batch decisions, source inspection,
and explicit evidence updates. Each selected proposal has its own result; a
stale or failed item does not hide successful saves. Writes use the existing
configured operator and project boundary and refresh feedback queries. These
mutations record proposals only: they never dispatch work, merge changes,
rewrite instructions, or change task acceptance. Review counts are not an
approval-rate or measured-benefit metric.

<!-- docs-check: ignore-path .tusker/feedback/improvements/ -->
