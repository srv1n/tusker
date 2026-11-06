---
kind: proposal                # doc, proposal, or decision
subject: work-experiment-protocol            # unique key; the one right name for this document
keywords: []            # search aliases a reader might type instead of the subject
part_of: overview       # subject of the parent document this sits under
describes: []           # coarse repository paths this document explains
status: proposed        # proposed, accepted, implemented, or superseded (acceptance records intent, not proof)
code_conformance: unverified # unverified, matches, drift, or not_applicable; matches needs last_verified scope and stamp
created: 2026-11-06      # date this document was first written
last_verified:          # date @ commit this document was last checked against code
read_when: "Planning or importing fixed cohort experiments." # one line: when a reader should open this
skip_when: "Operating normal task execution." # one line: when a reader should look elsewhere
updates: []             # current documents this change will update when implemented
sources: []             # links or records supporting this contract
decisions_locked: false # set true only when its updates are ready to land
---

# work-experiment-protocol

## Offline protocol

`compare-work-experiments.py plan --bundle DIR --check` validates `plan.json`; `report --bundle DIR --check` recomputes from `trials.json`; `import --bundle DIR --results FILE` merges saved records after validation. These commands never launch agents or contact providers. Limits are declarations and retrospective overrun checks, **not live enforcement**. A separately authorized execution route must enforce time, spend and cancellation before execution.

A `tusker.work-experiment-plan/v1` plan fixes suite/case, rubric and acceptance hashes, baseline/candidate effective configurations, exactly one changed factor, environment, order/seed, repetitions, trial cap, per-trial/total seconds and resource ceiling. A cost ceiling requires dated cached API-equivalent pricing; subscription usage is never known cash cost. Missing critical configuration or limits is incomplete. Case, config, rubric and complete plan hashes accompany every trial. Reimport is idempotent; changed duplicate evidence or trials outside the fixed cohort are rejected. Imports retain original records and never alter the cohort.

Reports retain missing, unknown, failed, cancelled and unscored trials. `score_sum_over_frozen_cohort` uses the full planned denominator and is a conservative observed score floor, not imputed missing quality. Observed scored means/dispersion are separate. Paired comparisons disclose every excluded pair. All recorded attempt and evaluator usage, including failures, enters resource totals and per-accepted token arithmetic; zero successes yields unknown per-accepted cost. Missing usage and dollar pricing remain visible through coverage counts. Per-trial records expose case outcomes; repeated reports preserve plan identity and recompute late-arriving results without overwriting evidence.

The example is explicitly synthetic arithmetic, including failure cost, a missing trial, absent dollar pricing and resource/time overruns. `real-run-template.json` is intentionally empty/incomplete. These examples establish no product performance, significance or universal model winner. The tools consume saved usage and evaluation results; no new runner, pricing service, provider or UI is introduced.
