---
kind: proposal
subject: work-measurement-and-improvement
title: Learning from completed work
keywords: [software-factory, measurement, learning, metrics, scorers, benchmarks, feedback, decision-drift]
part_of: overview
describes: [cmd/tusker/runtime_store.go, cmd/tusker/trace.go, cmd/tusker/trace_replay.go, cmd/tusker/v7_feedback_cmd.go, cmd/tusker/v7_feedback_canon.go, cmd/tusker/v7_escalation_digest_cmd.go]
status: accepted
code_conformance: unverified
created: 2026-11-06
last_verified:
read_when: "Planning task measurement, transcript attribution, evaluation, improvement proposals, or benchmarks."
skip_when: "Operating a live task or looking up current execution and closeout commands."
updates: [execution-observability-system, knowledge-and-feedback, serve-ui]
sources: [execution-observability-system, knowledge-and-feedback, coordinator-batch-mode]
decisions_locked: false
---

# Learning from completed work

Tusker should make it possible to explain where work went wrong, propose the
smallest useful change, and establish whether subsequent work improved. Start
with a passive report over existing records. Add targeted evaluation and
controlled experiments as the evidence becomes usable.

The desired result is less human rescue and rework per accepted outcome,
without increasing incorrect outcomes. Collection should add no mandatory
agent steps. This proposal consolidates the Warp interview, its fourteen
supplied screenshots, the accompanying Claude analysis, and the Tusker source
inspection. Its implementation is authorized; that does not change execution
authority, task lifecycle, or automation settings.

## Lessons from Warp

The useful loop is:

```mermaid
flowchart LR
  W[Work and attempts] --> E[Evidence and outcomes]
  E --> F[Recurring friction]
  F --> P[Proposed change]
  P --> V[Comparison and fresh work]
  V -->|Supported improvement| C[Adopted configuration]
  C --> W
```

| Surface in the screenshots | Application to Tusker |
| --- | --- |
| Agent definitions, images 1–2 | Make role, harness, model, effort, instructions, and access inspectable. A role and a model are separate choices. |
| Runs inbox, image 3 | Connect work across attempts and entry points. Preserve failed, cancelled, and unfinished attempts. |
| Conversation beside artifacts and timeline, images 4–5 | Let a person move directly from a claim to the diff, screenshot, check, or message supporting it. |
| Productivity and spending, images 6–7 | Show active work, waiting, review, rework, interventions, and resource use with explicit coverage. |
| Scorers, images 8–9 | Evaluate specific failure patterns with evidence, sampling, and an evaluation budget. |
| Improvement inbox, image 10 | Group recurring problems into reviewable changes; distinguish acceptance from demonstrated benefit. |
| Benchmarks, images 11–13 | Compare fixed task sets and configurations, preserving incomplete results and per-task failures. |
| Stack, image 14 | Invest first in evidence and improvement using existing execution infrastructure. |

The interview describes versioned configuration, shared traces, task-specific
evaluation, and model/harness comparisons. At 15:43, validating each suggested
improvement by replaying its affected runs is explicitly still a future step.
See the [workflow discussion](https://www.youtube.com/watch?v=LL0YmIyBKSU&t=225s),
[evaluation and improvement discussion](https://www.youtube.com/watch?v=LL0YmIyBKSU&t=570s),
and [benchmark discussion](https://www.youtube.com/watch?v=LL0YmIyBKSU&t=975s).

The benchmark description in images 11–12 identifies 29 self-contained tasks
distilled from real implementation work. This evaluates an implementation stage;
it does not establish the performance of the entire delivery workflow.

## Assessment of the Claude analysis

Keep its strongest recommendations: measure passively, reuse feedback machinery,
investigate decision drift, and defer expensive benchmarking until inputs and
outcomes can be compared. The following qualifications change the design.

| Claim or inference | Consolidated assessment |
| --- | --- |
| Nothing joins transcripts to tasks | Too broad. Managed runs already carry project, task/record, attempt, session, and log references. Historical interactive sessions need separate attribution work. |
| Join historical sessions through `tusker done` matches | Useful for discovery, with the uncertainty Claude already notes. A quoted command, failed call, or session covering several tasks must not attribute the entire session to one task. |
| Extend `tusker digest` for a read-only report | Reuse its reporting patterns, but its current ordinary path changes a watermark and escalation severity. The measurement path must be read-only regardless of its eventual command name. |
| Reconnect feedback candidates | A real routing mismatch was reproduced. Inspect and reuse the existing grouping logic; this is not evidence that an entire improvement system is nearly finished. |
| A scorer with 173 passes and no failures tells us nothing | It may be a useful regression guard, or it may be ineffective. Test known good and bad cases, review false positives and misses, then adjust sampling or retire it. Failure frequency alone is the wrong objective. |
| Only 13 of 53 improvement proposals are approved | Correct as displayed. The remaining proposals include pending review, so the fraction does not establish rejection rate or proposal quality. Approval still does not demonstrate improvement. |
| 42 minutes to PR versus 17 hours to merge proves human attention is the bottleneck | It suggests examining delivery waits. The screenshot does not establish cohort comparability, causes, or intervention effort. Stage medians cannot simply be added or subtracted. |
| Dashboard arithmetic roughly agrees with the claimed cost per PR | Keep Claude's caveat and also require aligned cohorts. The dashboard may include non-PR work and costs from work completed outside the period. Treat it as an illustration, not a verified unit cost. |
| With 29 tasks, a two-point score gap is less than one task | One task is about 3.45 percentage points only for an equally weighted binary pass rate. The displayed correctness metric may be graded or averaged over trials; its rubric is not established. The screenshot also warns of missing scores. |
| Every closed task becomes a benchmark for free | A close commit and a check are insufficient. Starting state, input context, environment, reproducible acceptance, and external dependencies also matter. Many tasks should never become benchmark cases. |
| Rebuild the daemon after measurement | Measurement may justify a targeted execution change. A daemon rebuild is not an assumed milestone. |

Decision history is a useful Tusker input to evaluation. It is not established
that Warp lacks comparable context. The relevant advantage is whether Tusker
can retrieve the correct governing decision and show the resulting violation.

## Implementation status

WMI-T-0001 through WMI-T-0012 and WMI-T-0014 are implemented and validated locally: passive collection/history/reporting, source-linked baseline,
connected details, feedback routing and improvement records, mechanical signals,
offline drift calibration, snapshots, benchmark cases and comparison tools,
and per-field usage presence preservation. The reconciled real baseline contains
10 tasks, 38 attempts and 1,361 turns; it is a bounded purposive sample.

Verification completed in stages: the complete UI, core Go and internal package
suites; repaired end-to-end suites; focused validation regressions; Python audits;
formatting, vet, vault validation, release integrity fixtures and the local build.
Nine dispatch-dependent recovery tests are explicitly dormant while the existing
production switch disables dispatch; UI/control and process cleanup are tested.
The GNU-tar release reproducibility check is skipped because that tool is absent.
The installed app and runtime were not updated. All 23 task checks passed at
commit `2a318445`; Tusker recorded 13 tasks as done.

The wave summary currently contradicts those task states: its older proof
projection expects authenticated receipts that the supported `done` path does
not produce. It reports zero delivered and missing proof; the pilot also retains
a stale dependency next action. These reporting defects are recorded in
[completion projection feedback](../../../.tusker/feedback/agents/2026-11-06-codex-done-wave-proof-projection.md).
The executed check results and task closure records remain separate evidence;
the wave's delivered count is not a reliable completion summary here.

The follow-up review corrections are tracked in
[WMI-T-0015](../../../.tusker/work/tasks/WMI-T-0015.md): private-folder snapshot
exclusions, stable transcript attribution across task selections, complete
human-turn coverage, strict fresh pilot evidence and symmetric baseline scoring,
and shared CLI/web calendar enrichment. Regression checks cover the concrete
failures; they do not supply real pilot observations.

WMI-T-0013 remains open. Its protocol and rubric are frozen, but the empirical
pilot has a repository application receipt and still needs held-out paired
evidence and at least five fresh eligible normal tasks. Implementation is not a measured
benefit; no savings or causal improvement is claimed. This proposal remains
accepted rather than implemented until that work is complete. See
[the pilot protocol](work-measurement-pilot.md).

## Initial source observations in Tusker

The following observations were made on 2026-11-06 before implementation. They
record the starting seams and gaps, not current command behavior or complete
capture across installed harnesses. The implementation status above describes
the subsequent work and its verification limits.

- [RunStatus](../../../cmd/tusker/runtime_store.go) contains project and work
  identifiers, runner/harness/model/effort, attempt and session identity, prompt
  and log paths, outcomes, and timestamps. Start with these explicit links.
- [TraceRecord](../../../cmd/tusker/trace.go) has fields for code SHA, model,
  prompt version, skill versions, and permissions. Field existence does not
  prove historical population. Configuration outside Git needs an effective,
  redacted snapshot or content identity as well.
- [ReplayTrace](../../../cmd/tusker/trace_replay.go) checks recorded transitions
  and optionally reruns tools. It does not rerun a task with a changed agent
  configuration.
- [Feedback routing](../../../cmd/tusker/commands_table.go) exposes `add` and
  `digest`. The reference help advertises additional commands. Running
  `tusker feedback candidates` returned `Unknown command`, although
  [candidate grouping](../../../cmd/tusker/v7_feedback_canon.go) and an internal
  dispatch case exist. The grouping uses explicit notes and fingerprints;
  it is not an LLM evaluation loop.
- [Signal structures](../../../cmd/tusker/v7_feedback_signal.go) already name
  categories including review loops, token burn, CLI friction, and closeout
  churn. Their presence does not establish collection or exposed commands.
- [digestCmd](../../../cmd/tusker/v7_escalation_digest_cmd.go) passes
  `MarkWatermark: true` and `ApplyStaleBump: true` on its ordinary path. Do not
  invoke it as a passive measurement collector.
- [Thin lifecycle code](../../../cmd/tusker/lifecycle_thin.go) records
  `closed_commit` in its done path; its review-pass path does not assign that
  field. Done can also report completion with no command checks. Benchmark
  eligibility must be explicit and must not impose executable checks on
  documentation or other work where they are inappropriate.

Claude's counts of matching local sessions and missing fields in 22 tasks are
reported observations from that analysis, not independently reproduced here.
They should guide a bounded capture audit, not become baseline metrics.

## Measurement contract

Keep the existing task and execution records as the source. Store derived
measurement only when it is needed for repeatability or performance. Retain
source references and collector versions so results can be explained.

| Concept | Meaning |
| --- | --- |
| Task | Intended outcome and its applicable acceptance criteria. |
| Attempt | One bounded execution effort, with its actual configuration and outcome. A task can have several attempts. |
| Evidence | Existing messages, changes, checks, artifacts, and human corrections tied to the relevant attempt. |
| Evaluation | A versioned criterion applied to evidence, with pass, fail, or unknown and the supporting references. |
| Improvement | A proposed code, configuration, or instruction change linked to observations and a way to judge its effect. |
| Experiment | A bounded comparison with fixed inputs, evaluation rules, and resource limits. |

These are relationships and output concepts, not a requirement for six new
stores or lifecycle state machines.

Attribution follows this order: explicit managed identity; observed structured
tool call plus repository and task context; heuristic candidate. Display the
basis and confidence. Ambiguous or unlinked sessions remain visible. A missing
link is not a zero-cost task. Sessions spanning tasks may require segment-level
attribution; do not silently divide their costs equally.

| Measure | Required interpretation |
| --- | --- |
| Coverage | Report linked, partially linked, ambiguous, and missing records, plus missing usage and outcome data. |
| Tokens and spend | Deduplicate cumulative usage and parent/child accounting. Preserve model, effort, caching, source, and missing fields where available. Separate measured usage, estimated API-equivalent cost, and actual charges. |
| Cost per accepted outcome | Use a stated cohort and include its unsuccessful attempts and evaluation overhead. Show unresolved work rather than calculating only from easy successes. |
| Time | Distinguish calendar duration, observed active time, and waits. Show unknown gaps. Session span is not continuous work. |
| Human involvement | Count actual human turns separately from injected tool messages. Distinguish clarification, product choice, review, and rescue where evidence permits. Turn count is a proxy, not minutes of effort. |
| Tusker overhead | Measure command counts, retries, duration, and output volume where captured. A share of tokens spent on commands is an estimate unless usage can be attributed at that boundary. |
| Outcome quality | Preserve acceptance results, later corrections, rework, and observed regressions. An agent's final message is not independent proof. |

The collector should read only selected project data and retain references or
bounded redacted excerpts rather than copying entire private transcripts into
the repository. Unknown data stays unknown.

SQLite WAL readers can change shared-memory bookkeeping even with a read-only
connection. Measurement therefore uses a private disposable copy of validated
database/WAL files, bounded at 512 MiB and rejected if source identities change
during copying. SQLite opens only the copy; cleanup removes it after use. This
is temporary read isolation, not a persistent measurement store, and does not
copy transcript contents into the repository.

## Evaluation and improvement

Use deterministic observations first: repeated failed commands, closeout retries,
repeated checks against unchanged relevant inputs, and known rework transitions.
Repeated checks are a flag to investigate, not automatically wasted work.

Pilot one qualitative evaluator: **decision drift**. It must identify the
applicable decision/spec revision, its scope, later user amendments, and the
delivered change or action that conflicts with it. Superseded instructions and
unresolved choices cannot support a violation. Missing authority or evidence
produces unknown. A finding recommends investigation; it does not rewrite the
task's acceptance or block close automatically.

Calibrate against a small reviewed set containing compliant work, actual
violations, superseded decisions, and insufficient evidence. Judge evaluator
precision, misses, usefulness, and cost. Keep the evaluator version fixed within
a comparison. Deleting redundant test code and reducing repeated test execution
are separate criteria.

An improvement proposal contains the recurring problem, source examples,
expected impact, smallest change, and measurement plan. Reuse the feedback
candidate path where it fits. Fix behavior in code or defaults when that is the
right owner; avoid accumulating increasingly long skill instructions.

Review proposals in a batch. Record acceptance, application, and measured
benefit separately. A merged instruction change is not proof that work improved.
This proposal does not authorize automatic merging or broaden worker execution.

## Build order and completion evidence

| Phase | Deliverable | Evidence that the phase is useful |
| --- | --- | --- |
| 1. Passive baseline | A report for a bounded sample of real work, using managed links first and clearly marked historical candidates. | Rows can be traced to sources; ambiguous and failed attempts remain visible; usage is deduplicated; collecting changes no tracker/runtime state and launches no agents. |
| 2. Connected work view | Existing task/run detail connects attempts, conversation, artifacts, checks, configuration, and corrections. Repair candidate routing and misleading help within this work. | A person can explain a troublesome task and reach the evidence without searching several tools. No mandatory worker reporting step is added. |
| 3. Targeted improvement | Mechanical observations plus one calibrated decision-drift evaluator feed an improvement inbox. | A recurring problem produces a useful, reviewed change with cited evidence; false positives and evaluation costs are visible. |
| 4. Controlled comparisons | A small curated suite compares one configuration change at a time, then observes fresh work. | The change improves a prespecified measure without degrading acceptance or increasing rescue; incomplete results and run variance are reported. |

For phase 1, sample roughly ten tasks across smooth successes, failures, and
rescued work rather than only closed tasks. The first result should identify
the most promising intervention and whether capture gaps prevent measuring it.
This can begin as a small report using existing records; a broad UI redesign
or new orchestration framework is unnecessary to answer that question.

Use the report to choose between likely candidates such as unnecessary
verification, repeated context gathering, closeout churn, and decision drift.
Do not assume the winner before looking at the records.

## Benchmark eligibility and controls

Maintain two explicit case types: faithful reproductions of historical tasks,
and self-contained tasks distilled from them. A case needs an initial repository
state, task input, applicable instructions and decisions, effective agent
configuration, environment/dependency setup, and reproducible acceptance.
Preserve relevant dirty inputs when a commit alone was not the starting state.
Keep final solutions and later conversation out of the candidate's initial
context. External services and unavailable fixtures can make a task ineligible.

Keep task sets and evaluators fixed for each comparison. Vary one factor first;
repeat close comparisons as budget permits, retain per-task outcomes, and
validate on held-out or subsequent real work. Report sample size and coverage
alongside scores. Model-routing changes need evidence for the relevant task
class rather than a universal winner inferred from one aggregate.

Declare a resource ceiling before launch. The current interactive-session rule
against daemons and nested workers remains in force. A separately authorized
operator-run experiment can be designed later; neither a particular CLI nor
an Ubuntu host is a prerequisite established by this proposal. Subscription
usage is not equivalent to free compute or a known per-task cash cost.

## Product boundary and next decision

The proposed next deliverable is the passive baseline report, followed by the
smallest correction supported by its evidence. Exact command spelling, report
layout, and storage additions are implementation choices to settle against
existing code. Retention bounds and the future experiment budget need explicit
values before those capabilities run.

Reuse existing agents, execution routes, project configuration, task contracts,
and knowledge. Hosted compute, inference resale, organization-wide permissions,
new chat integrations, a mandatory foreman, and a daemon rebuild are outside
this initial scope. The useful standard is a connected path from work to
evidence to a measured improvement.

## Task handoff

The detailed implementation contracts are recorded in epic
[WMI](../../../.tusker/work/epics/WMI.md) and inert wave
[W-0051](../../../.tusker/work/waves/W-0051.md). Recording them does not start
execution or mark this proposal implemented. The tasks settle the initial
interfaces and bounds while leaving ordinary implementation details with
their owners.

| Stage | Task | Deliverable |
| --- | --- | --- |
| Passive baseline | [WMI-T-0001](../../../.tusker/work/tasks/WMI-T-0001.md) | Read-only collection of managed task evidence. |
| Passive baseline | [WMI-T-0002](../../../.tusker/work/tasks/WMI-T-0002.md) | Bounded historical session attribution with explicit uncertainty. |
| Passive baseline | [WMI-T-0003](../../../.tusker/work/tasks/WMI-T-0003.md) | Usage, time, involvement and coverage report with honest denominators. |
| Passive baseline | [WMI-T-0004](../../../.tusker/work/tasks/WMI-T-0004.md) | Audit real work and select one measurable intervention. |
| Connected work | [WMI-T-0005](../../../.tusker/work/tasks/WMI-T-0005.md) | Restore candidate routing and correct misleading help. |
| Connected work | [WMI-T-0006](../../../.tusker/work/tasks/WMI-T-0006.md) | Connect metrics, attempts, artifacts and corrections in existing details. |
| Targeted improvement | [WMI-T-0007](../../../.tusker/work/tasks/WMI-T-0007.md) | Derive evidence-backed mechanical friction observations. |
| Targeted improvement | [WMI-T-0008](../../../.tusker/work/tasks/WMI-T-0008.md) | Define and calibrate decision-drift judgments. |
| Targeted improvement | [WMI-T-0009](../../../.tusker/work/tasks/WMI-T-0009.md) | Review improvement proposals with separate application and effect evidence. |
| Controlled comparisons | [WMI-T-0010](../../../.tusker/work/tasks/WMI-T-0010.md) | Capture effective initial attempt inputs and their limits. |
| Controlled comparisons | [WMI-T-0011](../../../.tusker/work/tasks/WMI-T-0011.md) | Curate eligible faithful and distilled benchmark cases. |
| Controlled comparisons | [WMI-T-0012](../../../.tusker/work/tasks/WMI-T-0012.md) | Plan bounded experiments and compare imported results offline. |
| Controlled comparisons | [WMI-T-0013](../../../.tusker/work/tasks/WMI-T-0013.md) | Assess one applied improvement against held-out and fresh work. |
| First observed correction | [WMI-T-0014](../../../.tusker/work/tasks/WMI-T-0014.md) | Preserve explicit zero token observations separately from missing usage. |

The first report uses a proposed `tusker measure` entry point, an explicit task
cohort, and optional selected transcript/pricing manifests. It does not collect
all local history or add a persistent measurement database. Historical reads
are bounded at 64 MiB per input and 256 MiB per invocation; reaching a bound
is reported as incomplete coverage. Managed task selection is capped at 100.

Decision-drift calibration and experiment comparison begin with offline
artifacts. They do not add an agent runner. Attempt snapshot retention follows
the existing seven-day terminal-artifact policy, with active attempts protected.
The final pilot requires actual application evidence and at least five fresh
eligible tasks; insufficient data remains an outstanding prerequisite. A
positive effect is not required: regression or inconclusive findings are valid
learning outcomes when supported by completed observations.

## Supporting sources

- [Latent Space interview with Zach Lloyd](https://www.youtube.com/watch?v=LL0YmIyBKSU),
  published 2026-11-03; supplied screenshots numbered 1–14. Dashboard values
  are presentation observations, not independently audited results.
- [Warp factory definitions as code](https://www.warp.dev/blog/software-factory-as-code)
  explains versioning configuration and agent roles.
- [Warp factory benchmarks](https://www.warp.dev/blog/warp-factory-benchmarks)
  describes task/configuration comparisons and warns about experiment cost.
- [Warp skill improvement loop](https://www.warp.dev/blog/self-improvement-loop-for-skills)
  describes feedback leading to a reviewed skill change.
- [Execution observability](../execution-observability.md),
  [knowledge and feedback](../knowledge-and-feedback.md), and
  [coordinator batch proposal](coordinator-batch-mode.md) provide related Tusker
  context. The source links above identify the initially inspected seams;
  existing docs are not a runtime validation of this implementation.
