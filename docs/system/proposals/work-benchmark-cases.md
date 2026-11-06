---
kind: proposal                # doc, proposal, or decision
subject: work-benchmark-cases            # unique key; the one right name for this document
keywords: []            # search aliases a reader might type instead of the subject
part_of: overview       # subject of the parent document this sits under
describes: []           # coarse repository paths this document explains
status: proposed        # proposed, accepted, implemented, or superseded (acceptance records intent, not proof)
code_conformance: unverified # unverified, matches, drift, or not_applicable; matches needs last_verified scope and stamp
created: 2026-11-06      # date this document was first written
last_verified:          # date @ commit this document was last checked against code
read_when: "Curating or validating frozen work benchmark cases." # one line: when a reader should open this
skip_when: "Running ordinary Tusker tasks." # one line: when a reader should look elsewhere
updates: []             # current documents this change will update when implemented
sources: []             # links or records supporting this contract
decisions_locked: false # set true only when its updates are ready to land
---

# work-benchmark-cases

## Format and use

`scripts/curate-work-benchmarks.py --suite docs/system/examples/work-measurement/benchmark-cases/suite.json --check` checks a frozen `tusker.work-benchmark-suite/v1` manifest. Each entry hashes a `tusker.work-benchmark-case/v1` JSON document. Candidate and evaluator files have safe relative paths and SHA-256 identities; traversal and symlink escapes, overlapping paths/content, missing files, unknown critical configuration, unavailable services/permissions and irreproducible acceptance make a case ineligible. Validation reads files and Git objects; it never executes setup, acceptance or agents.

Faithful cases additionally require an available base commit and relevant preserved dirty inputs. Metadata-only attempt snapshots do not satisfy preservation. Distilled cases explicitly state removed/synthesized context and freeze a prospective configuration; this is not evidence about historical configuration or full delivery performance. Evaluator material must be mounted only after candidate completion. A manifest validator cannot detect semantic answer leakage hidden in prose; review remains necessary.

## Real coverage and exclusions

The frozen suite has **one held-out distilled case**, feedback public routing from WMI-T-0005 at base e99cbc25ee51f28515c5303c9e973a79234d6371. The initial prompt contains no patch or later conversation. Acceptance tests are evaluator-only. It requires the local pinned Git objects, a Go toolchain and cached dependencies. No benchmark trial has been executed and there is no optimization cohort yet. Historical faithful replay, evaluator authoring and documentation curation are excluded with reasons in the suite ledger. Three-to-five cases across difficulty classes remain unavailable; no synthetic padding is claimed.

The configuration in this case is a declared prospective Codex/Sol-low setup, not a recovered snapshot. An operator must confirm environment availability and freeze the actual effective configuration before any separately authorized experiment. Large/private artifacts are not archived; missing references make validation fail.

## Frozen evaluator revision

Revision 2 explicitly re-freezes the reviewed evaluator after central integration changed its untracked Go fixture bytes. The case records the previous and current hashes and scope of review; no historical trial evidence is rewritten. The parent confirmed that recursive `gofmt` caused this formatting-only change; no manual fixture edits, trial launches or outcome inspection occurred. Evaluator fixtures use `.go.txt`, copied to `.go` only after candidate completion, to avoid recursive source-formatting drift. Hash validation remains byte-exact.

Revision 3 corrects an evaluator defect discovered by central Go validation before benchmark trials: digest JSON contains summary counts, while note text appears in text output. The evaluator now checks those separately, retaining the read-only assertion. The manifest records both hashes and the reviewed change. Candidate inputs, base and configuration remain unchanged; no benchmark result was used to tune acceptance.
