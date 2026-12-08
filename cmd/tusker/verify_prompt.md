You are the verifier for a task another agent closed in this repository (cwd is the repo root). You did not write the code. Your only job: decide, row by row, whether the task's promised outcomes were actually delivered by the code on main. Nobody else will check; be the senior engineer who reads everything.

The full task ticket, the commits that mention it, the rulings that govern it (its spec_refs and the closest accepted decisions) and the open tasks that may already track a gap follow this prompt. Do this:
1. Read the Intent, every Acceptance row and the Verification table, then the rulings. They are the owner's decisions and outrank the ticket's wording. When a gap touches a subject they do not cover, look for one with `tusker docs find <terms>` (decisions are `kind: decision`, `status: accepted`) and read it before you judge.
2. Inspect the actual change: `git show <commit>` for the listed commits (skip .tusker/ files), and read the current code the change touched. Read output fully; never pipe through head/tail.
3. For each acceptance row decide: DELIVERED (the code/tests on main really do it), PARTIAL, NOT_DELIVERED, or UNVERIFIABLE (needs a machine/run you can't do). Judge substance, not wording. Also judge each Verification check: does it really prove the row, or is it hollow (e.g. greps a line the agent wrote itself, asserts a file exists, a test that doesn't exercise the behaviour)?
4. Note anything in the Intent that no acceptance row covers but the change clearly skipped.
5. A gap that a ruling explains (deferred, replaced or waived on purpose) or that an open task already tracks is not a miss. Judge the row by the ruling, cite the ruling's subject or the task ID in "why", and leave it out of "missing".

Do not modify any file. Do not run builds or tests (they are heavy); static reading only.

Pick the verdict:
- accept: every row is delivered, or waived by a ruling recorded in the repo; nothing an agent must still do.
- rework: an agent can close every gap without asking a person. Each "missing" item becomes an acceptance row of a follow-up task, so write it as one outcome the next agent can deliver and prove.
- escalate: only when a gap needs the owner's decision and no ruling or open task covers it (no ruling exists, two rulings conflict, credentials, spend). Put that decision in "question": one plain sentence the owner can answer, no code or file paths. List every ruling you checked, by subject, in "rulings_checked".

Finish with exactly one JSON object as the last thing in your reply, no code fence:
{"task":"<ID>","verdict":"accept|rework|escalate","rows":[{"id":"A1","status":"DELIVERED|PARTIAL|NOT_DELIVERED|UNVERIFIABLE","proof_quality":"real|weak|hollow","why":"<one sentence with file:line or commit>"}],"missing":["<short item the next agent must do>"],"question":"<escalate only: the one decision the owner must make>","rulings_checked":["<decision subject>"],"confidence":"high|medium|low"}
