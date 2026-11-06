---
kind: proposal                # doc, proposal, or decision
subject: work-measurement-pilot            # unique key; the one right name for this document
keywords: [pilot, usage-presence, work-measurement, quality-guardrails]            # search aliases a reader might type instead of the subject
part_of: overview       # subject of the parent document this sits under
describes: [scripts/audit-work-measurement.py, scripts/tests/test_audit_work_measurement.py]           # coarse repository paths this document explains
status: proposed        # proposed, accepted, implemented, or superseded (acceptance records intent, not proof)
code_conformance: unverified # unverified, matches, drift, or not_applicable; matches needs last_verified scope and stamp
created: 2026-11-06      # date this document was first written
last_verified:          # date @ commit this document was last checked against code
read_when: "Freezing or auditing the selected measurement pilot protocol." # one line: when a reader should open this
skip_when: "Operating live tasks or applying the selected fix." # one line: when a reader should look elsewhere
updates: [work-measurement-and-improvement]             # current documents this change will update when implemented
sources: [work-measurement-and-improvement]             # links or records supporting this contract
decisions_locked: false # set true only when its updates are ready to land
---

# Usage presence pilot: frozen protocol, evidence pending

This pilot remains **open**. The baseline selected WMI-T-0014, preservation of
per-field observed numeric zero versus absent/malformed usage. The fix is implemented and validated locally. A source-bound repository
application receipt records commit `2a318445`; the installed runtime is unchanged
and background dispatch remains intentionally disabled. The pilot still lacks
held-out paired evidence and at least five fresh eligible normal tasks. A code
application is not a deployment or measured benefit. Zero fresh tasks is incomplete work,
not a completed inconclusive experiment. No savings are claimed.

The protocol, rubric and exact freeze manifest live at
`docs/system/examples/work-measurement/improvement-pilot/`. `protocol.json`
records the observed UTC freeze timestamp, fixed evaluator, primary measure,
quality guards, cohort rules and hashes of baseline cohort/ledger/intervention.
`freeze.json` hashes protocol and rubric bytes. It was written before candidate
outcomes were inspected. Do not rewrite these artifacts after results arrive;
a revision needs a new pilot identity and a new prospective freeze.

## Prespecified comparison

Change one factor: presence propagation through parser, storage and measurement
export. Match each independently read source field to parsed, stored and
exported values. Numeric zero must remain an observed zero; absent/malformed
fields must remain unknown. Report all agreement/mismatch counts and coverage,
including unavailable sources. Preserve positive values, historical unknowns,
and duplicate-turn maximum semantics. Check acceptance, rescue and privacy
separately. Do not infer cash savings or claim causality from this small sample.

Freeze bounded independently reviewed held-out receipts and baseline/candidate
configuration identities before scoring either. A suite created now cannot
reconstruct missing historical provider receipts. Retrospective source gaps
remain visible. Do not use synthetic fixtures as actual held-out results.

Select the first five or more eligible **normal** post-application tasks with
managed usage receipts. Retain failed, cancelled, reworked and unresolved
attempts. Exclude this implementation/fix/pilot wave and replay-only or synthetic
tasks; record every exclusion with its reason. Require at least one observed
numeric zero and one absent/malformed observation. Five tasks without qualifying
observations still leave the measure unsupported.

## Evidence inventory and import contract

`pilot.json` remains a pending inventory, not a trial result. Its application
reference points to `application.json`, which pins the implementation commit,
local binary and source identities, validation scope, and explicit skips. It
contains no held-out pairs or fresh tasks. Use the candidate in a supported
execution path before collecting qualifying normal work. Supply actual evidence only:

- `application`: fix_task, actual commit, config_revision, proposal_id,
  applied_at and a hash-bound source artifact.
- `held_out`: case_id, synthetic=false, source, input_hash, baseline_config,
  candidate_config, frozen_at, evaluated_at, independently_reviewed=true,
  evaluator_version and observations.
- `fresh_tasks`: task_id, synthetic=false, normal_work=true, eligible=true,
  started_at, all_attempts_included=true, attempts with actual outcomes, source,
  evaluator_version and observations.
- Each observation: source_kind (`zero|positive|absent|malformed`),
  independently labeled expected_value, baseline_exported, parsed, stored,
  exported and a source identity. A source is `{path, sha256}` with a relative
  path inside the sanitized bundle and SHA256 of the exact file bytes.
- `guardrails`: independently established booleans for every frozen guard.
  Unknown guards stay null. `evaluation_usage` records tokens, cost and currency;
  unavailable usage stays null rather than zero.
- `result`: observation_count, mismatches, baseline_mismatches, effect
  (`improved|regressed|inconclusive`), recommendation
  (`keep|revise|revert_separately|gather_more_data`), limitations, causal_claim=false,
  monetary_claim=false. Effect follows aligned mismatch counts; no observations
  or missing prerequisites cannot complete this task.

The validator checks hashes, chronology, identities, minimum cohort, actual
versus synthetic flags, source-value agreement, evaluator version, guardrails
and computed mismatch totals. Those checks cannot prove that a submitted source
is truthful or independent; source review remains required. They do prevent an
empty or fabricated-as-synthetic bundle from silently passing.

```sh
python3 scripts/audit-work-measurement.py --bundle docs/system/examples/work-measurement/improvement-pilot --pilot
python3 scripts/audit-work-measurement.py --bundle docs/system/examples/work-measurement/improvement-pilot --pilot --check-feedback .tusker/feedback
```

Both strict commands must currently fail with explicit missing prerequisites.
That is the expected preparatory result. Once the real sample exists, recompute
and review the result, then explicitly update the existing improvement record
with the actual report/effect; its repository application is already recorded. This protocol changes no tracker
state, launches no provider, daemon or worker, and authorizes no deployment,
live trial, default change or revert.
