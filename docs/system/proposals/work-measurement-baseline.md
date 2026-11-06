---
kind: proposal
subject: work-measurement-baseline
title: Real-work baseline and first capture correction
keywords: [measurement, baseline, usage-presence, capture-gaps]
part_of: overview
describes: [scripts/audit-work-measurement.py, cmd/tusker/work_measurement_collect.go, cmd/tusker/runtime_store.go]
status: proposed
code_conformance: unverified
created: 2026-11-06
last_verified:
read_when: "Reviewing the source-audited real-work baseline or its selected capture correction."
skip_when: "Operating live work or seeking evidence of measured improvement."
updates: [work-measurement-and-improvement]
sources: [work-measurement-and-improvement]
decisions_locked: false
---

# Real-work baseline and first capture correction

The strongest supported next step is to preserve whether a managed token field
was actually reported. The baseline cannot rank task efficiency or human rescue:
its historical capture gaps are too large. [WMI-T-0014](../../../.tusker/work/tasks/WMI-T-0014.md)
records the bounded correction; the final pilot now depends on it. This baseline
recommends the change and supplies no application or benefit evidence.

## Cohort and independent source audit

The cohort manifest (`docs/system/examples/work-measurement/baseline/cohort.json`) selects
ten real Tusker tasks on 2026-11-06: RTH-T-0001 through RTH-T-0008,
WML-T-0001 and FIX-T-0001. This is a purposive diagnostic sample, not a random
sample or a comparison of equivalent tasks. Every inclusion and exclusion has
an explicit reason. It retains uncertain work instead of replacing missing cases
with easy completions.

Before inspecting collector output, the
audit ledger (`docs/system/examples/work-measurement/baseline/ledger.json`) was captured
from project-scoped, read-only SQLite queries and a capsule/task-source chain
for every selected task. Every managed unsuccessful attempt is individually
recorded. Selected turn identities are independently hashed from their source
rows for reconciliation. Raw transcripts, command arguments and private source
paths are excluded; an ignored local resolution map connects opaque locators.

| Observation at capture | Result | Interpretation |
| --- | ---: | --- |
| Selected tasks | 10 | Nine tracker `done`, one `ready`; state alone is not independent acceptance. |
| Tasks with managed attempts | 7 | Three missing managed histories remain in coverage. |
| Managed attempts | 38 | 31 succeeded, 2 cancelled, 1 early_exit, 3 blocked, 1 failed. |
| Stored turn rows | 1,361 | A row can be a start/update without a usage observation. |
| All-zero token rows | 900 | Unknown usage, not 900 free turns. |
| Rows with positive usage fields | 461 | Partial observable usage; no complete cost claim. |
| Positive stored token totals | 95,487 | Raw stored total-token sum; not an audited provider bill or complete task-cost denominator. |
| Referenced artifact paths unavailable | 152 / 152 | Failure causes, human rescue and effective configurations cannot be reconstructed from these files. |

RTH-T-0001's capsule reports a manual requeue in the motivating problem, and
RTH-T-0004 reports repeated review rejection. These are historical problem
statements, not counted rescue events during the sampled implementation.
RTH-T-0004's managed failed/blocked outcomes are actual stored observations;
their cause and any human rescue remain unknown. RTH-T-0007 is tracker `done`
with a cancelled-only managed history, demonstrating why run success and task
acceptance must remain separate. RTH-T-0008, WML-T-0001 and FIX-T-0001 have no
managed attempts in the selected project. FIX-T-0001 remains open; this audit
does not infer that its implementation or full verification is complete.

No selected raw transcript manifest or duplicate provider-usage example was
established. The audit checks usage identity uniqueness and preserves every
stored turn; it does not pretend that unique row IDs prove provider billing
semantics or parent/child accounting. Current snapshots cannot establish a
historical initial workspace or faithful historical replay.

## Ranked interventions

| Rank | Candidate | Recurrence and disruption | Measurement and uncertainty |
| --- | --- | --- | --- |
| 1 | Preserve token-field presence | 900 zero-default rows cannot distinguish omission from observed zero. | Exact parser/store/export agreement is directly testable. Human minutes and money remain unknown. |
| 2 | Preserve bounded evidence summaries before pruning | Every referenced artifact path is unavailable. | Requires a separate retention/redaction decision; no basis to change retention silently. |
| 3 | Restore feedback candidate routing | One documented route mismatch; WMI-T-0005 already owns it. | Regression testable, but baseline lacks recurrence frequency or downstream benefit evidence. |

The chosen correction belongs in `RunTurn`/`SaveTurn`/turn readers, shared usage
extraction, and the existing Codex/Claude live and exec ingestion paths. The
parser currently stores integer maxima and ignores all-zero observations;
SQLite defaults omitted counters to zero, and updates retain only values greater
than zero. The measurement collector must therefore treat historical zero
fields as missing. Adding presence for future observations is narrower than
changing artifact retention and directly fixes a proven ambiguity.

The intervention record (`docs/system/examples/work-measurement/baseline/intervention.json`)
fixes the expected outcome, owner seams, primary measure, quality guardrail and
follow-up cohort. Success means explicit provider-reported zero survives to an
available exported value while absent/malformed/negative fields remain unknown.
Preserve positive-counter and replay behavior, label computed totals honestly,
and never backfill historical unknowns. The follow-up uses at least five fresh
normal tasks after actual application, retaining failed attempts and exclusions.
No provider work or artificial sample generation is authorized here.

## Reconciliation and limits

Run `python3 scripts/audit-work-measurement.py --bundle docs/system/examples/work-measurement/baseline`
to compare the saved versioned report with the independent ledger. The checker
requires exact selected IDs, attempt identities/outcomes, turn/usage counts,
unknown-field coverage, artifact availability, selected content identities and
a concrete unapplied intervention. Mismatch tests deliberately corrupt counts,
coverage, sources, missing rows and duplicate usage.

The saved real report (`docs/system/examples/work-measurement/baseline/report.json`)
reconciles with the immutable independent ledger: all ten task IDs, 38 attempts,
1,361 usage/turn rows, outcomes, unknown-field coverage, unavailable artifacts,
summary counts and selected turn content identities passed the audit. The exact
invocation is recorded in capture.json (`docs/system/examples/work-measurement/baseline/capture.json`);
it explicitly selected registered project UUID `01M0Q4C79K5R8NY8H57AJC2GB5`.

The audit also found a real default-selection defect. Without explicit
`--project`, the initial CLI capture used config slug `tusker` and returned zero
attempts. The sanitized failed capture (`docs/system/examples/work-measurement/baseline/identity-mismatch-report.json`)
and discrepancy record (`docs/system/examples/work-measurement/baseline/discrepancy.json`)
preserve that observation. Explicit registered identity recovers all 38 expected
attempts. The default-route correction is implemented. A rebuilt CLI resolved
the registered UUID without `--project` and returned the same ten tasks and
38 attempts; the default-route and usage regression checks pass. The ledger was not
rewritten to fit the output.

There is no measured improvement, accepted-outcome cost or cash-savings claim.
