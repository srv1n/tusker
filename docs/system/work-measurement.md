---
kind: doc                # doc, proposal, or decision
subject: work-measurement            # unique key; the one right name for this document
keywords: []            # search aliases a reader might type instead of the subject
part_of: overview       # subject of the parent document this sits under
describes: [cmd/tusker/work_measurement.go, cmd/tusker/work_measurement_metrics.go, cmd/tusker/work_measurement_cmd.go]
status: current         # current, or superseded (then set superseded_by)
code_conformance: unverified
created: 2026-11-06      # date this document was first written
last_verified:          # date @ commit this document was last checked against code
read_when: "Reading passive task measurement coverage and report semantics." # one line: when a reader should open this
skip_when: "Operating task lifecycle or dispatching work." # one line: when a reader should look elsewhere
---

# Passive work measurement

`tusker measure --tasks APP-T-0001,APP-T-0002` prints compact Markdown.
Add `--json` for the versioned `tusker.work-measurement/v1` contract. Existing
`--vault` and `--project` selection applies. The cohort is an explicit set of
1–100 task IDs from that vault. Default selection resolves its registered runtime
project identity; ambiguous registrations require explicit selection. It includes
unresolved tasks and all observed
attempts. There is no reporting-window filter. Collection does not call digest,
write a watermark or cache, change escalation severity, or launch work. Saving
stdout with shell redirection is a caller action. To prevent SQLite WAL readers
from changing source shared memory, collection opens only a private, bounded
DB/WAL copy. Source changes during copying are reported as unavailable evidence;
the copy is removed on exit.

## Coverage and outcomes

Every nullable value carries availability, reason, and source references.
Unknown is different from measured zero. Sources remain available in JSON and
Markdown for drill-down. Markdown shows file basenames and opaque references;
the explicit local JSON export retains full source provenance. Incomplete, malformed, inaccessible, unattributed and
bounded-out sources remain visible as diagnostics. Synthetic CLI projection
benchmarks are not inputs and are not real task costs.

A task's closed state is a lifecycle observation. It does not establish
independent acceptance. Command checks, review acceptance and later rework are
separate nullable observations. Command-checked tasks require recorded pass/fail
results on command verification rows; pending rows do not count. Explicit task
`accepted_by` (human/reviewer) and `accepted_at` metadata supports acceptance
only while the task remains closed. A current rework state proves a rework
observation; absence of that state does not prove no historical rework. Current runtime capture often lacks these,
active/wait intervals, actual charges, subscription usage and rescue labels;
those values stay unknown. Counts of human turns are a proxy, never minutes.
A task without a PR remains in the cohort.

## Usage and cost

Managed usage records preserve per-field provenance. A provider's explicit
numeric zero is available with `observed` provenance; an absent, malformed,
negative, fractional or overflowing counter stays unknown. A total computed
from two known components is labeled `derived`. Legacy positive counters remain
readable; legacy default-zero counters stay unknown and are never backfilled.
Replays retain the highest counter and prefer observed provenance on equal
values. These rules apply through live ingestion, exec replay, storage and export.

Canonical usage identities deduplicate repeated ingestion. Conflicting duplicate
identities make totals unknown. Cumulative counters are differentiated within
their scope; a decrease starts another counter epoch. Mixed delta and cumulative
observations without canonical identity are unknown. Known inclusive parent
totals replace child totals. Unknown parent/child overlap prevents a precise
total. Model, effort and cached input are retained separately.

`--transcripts manifest.json` selects only named local files; it does not scan
home directories. Its schema is `tusker.transcript-manifest/v1` with `files`
entries containing `path`, `provider` (`codex` or `claude`), `project_id`,
`repository`, and optional `session_id`. Paths are relative to the manifest.
Heuristic mentions and observed task commands do not attribute the whole
session's tokens or human effort. Multi-task sessions remain unallocated.

Optional `--prices prices.json` supplies a dated local snapshot, never a network
lookup:

```json
{"schema":"tusker.work-measurement-prices/v1","version":"example-v1",
 "date":"2026-11-06","models":{"example-model":{
 "input_usd_per_million":2,"cached_input_usd_per_million":0.5,
 "output_usd_per_million":4}}}
```

These example rates are illustrative. Missing exact model prices or cache
semantics means unknown estimate. API-equivalent estimates are separate from
actual charges and subscription usage. Cost per accepted outcome exposes both
its cost numerator and independent-acceptance denominator. It is unavailable
with no accepted outcomes or incomplete attribution/cost coverage, and otherwise
provisional because an API-equivalent estimate is not an invoice. All observed
attempts, including failures and evaluation overhead when captured, belong to
the numerator; selecting only cheap successes is not supported.

## Time and command overhead

Task creation/closure bounds provide a calendar union across the cohort.
Explicit active and waiting intervals are merged separately to avoid overlap.
Session start/end is never treated as continuous active work. Missing timestamps,
clock skew and unobserved gaps stay unknown; overlapping active/wait observations
are not subtracted from stage medians.

Structured Tusker command observations can report counts, failures, retries,
duration and output bytes when captured. There is no per-command token
attribution. `--signals` adds deterministic investigation leads and their
explanations, including unknown/no-signal results. These leads never establish
waste, change lifecycle state, or promote feedback.

This chapter documents the passive report, not completion of the entire
[learning proposal](proposals/work-measurement-and-improvement.md).
