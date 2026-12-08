# Documentation authoring

Use a supplied canonical document directly, or `tusker docs find <query>` to
locate its owner. Update the existing subject in place.
One corpus serves humans and agents: every doc, decision, proposal and
evidence record lives at `docs/system/<domain>/<subject>.md`, in the shape
the router gives. `.tusker/` holds tracker state and thin pointers only.
Tusker accepts specifications produced by any planning method.

For unresolved product choices, use an available external design method such
as `grilling`, or the user's chosen method. A supplied adequate spec skips that
discussion. Preserve decisions, constraints, acceptance, and open questions.
Use an available writing skill for prose; otherwise lead with the outcome,
name the actor, and retain exact commands, permission boundaries, uncertainty,
expected results, and failure paths. Missing optional skills do not block this
local procedure or authorize an installation.

When task conversion is requested, use `TRACK.md` and its handoff guidance.
Settle shared interfaces, ownership and proof scenarios before handing off.
A documentation edit alone needs no task or design interview.

Create through `tusker new doc <subject> --kind doc|decision|proposal|evidence
--domain <d> --topics <t1,t2> --read-when <line> --skip-when <line>
[--keywords <csv>]`. It slugs the subject into the file name, checks domain
and topics against `.tusker/docs.yaml`, and starts docs current, proposals
proposed, decisions accepted, evidence final (`--status` overrides). A
decision needs `--decided-by`; evidence needs `--question` and `--verdict`
(`--date`, `--raw` optional). `tusker new doc findings --domain <d>` writes
that domain's `findings.md`; a new evidence record prints the findings row it
still needs. Without a docs.yaml domain list the command keeps the legacy
layout (`domains/<d>/`, `proposals/`, `decisions/`).

`code_conformance` (`unverified|matches|partial|drift|not_applicable`) is
independent of status; `matches` needs a `last_verified` date, commit, and
`describes` scope (`tusker docs verify` stamps it). A `partial` or `drift`
decision names the gap in prose and must be owned by an open task whose
`spec_refs` names it, or `tusker check` fails. Mark verification dates only
after checking behavior. Keep metadata out of the reading prose. Migration:
preview `tusker docs adopt --migration`, edit the table, apply it; originals
stay until you retire them.

Keep executable details near their owning subject. Proposals name `updates:`
targets; changed behavior lands with its documentation or an explicit
follow-up task. Preserve decision links instead of copying their contents.

Check changed docs with `tusker check --only docs`. Refresh
`tusker check --fix` when graph metadata, paths, or links change; generated maps
are outputs. Run `tusker check --only validate` for project-canon or task-contract changes.
Supersede with `--supersedes <old>` so old links resolve forward. Raw logs
belong in scratch under configured retention.
