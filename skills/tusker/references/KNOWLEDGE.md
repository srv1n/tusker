# Knowledge

All product knowledge lives under `docs/system/` and stays readable with
ordinary Markdown links after Tusker is removed. `.tusker/` holds tracker state
and thin pointers only, never duplicate product prose. Do not create an
agent-only memory corpus.

A document's `subject` is its stable identity across moves; its path is the
file link. Prefer normal relative Markdown links. Front-matter edges
(`updates`, `decides_for`, `sources`, aliases, supersession) enrich the same
documents but are never required to read them. Lifecycle (`status`) says
where a document stands; `code_conformance`
(`unverified|matches|partial|drift|not_applicable`) says whether the code was
checked against it. Acceptance records intent, not
implementation proof. Product decisions are docs; work and lifecycle decisions
stay with the tracker.

For a known document or packet reference, read its governing section directly.
Otherwise use `tusker docs find <query>` and the matching `read_when` section;
on a weak hit, dig where the printed docs tree points. Expand to
`docs browse` or `docs backlinks` only if that leaves a specific gap;
check targeted help when syntax is uncertain. A documented answer comes from a
current doc read now, or is **not in canon**.

Before quoting a doc about code, check its `code_conformance` and `tusker list docs
--stale`; label a stale, drift, or unverified doc as such.

When the user rules, update the decision doc in the same session, or run
`tusker new doc <subject> --kind decision --domain <d> --topics <t>
--decided-by <who> [--supersedes <old>]`.

## Truth labels

| Label | Authority |
|---|---|
| current docs | documented current contract |
| inspected source | implementation read now, not executed proof |
| observed behavior | exact command, environment, and build observed now |
| historical rationale | past decision, not current behavior |
| inference | conclusion from cited inputs, uncertainty retained |

## Resume and resolve gaps

Use the capsule for task status and the full packet for implementation. Preserve
acceptance, conditions, non-goals, and ownership. Follow its exact references;
a domain index helps only when the owning document is not already identified.

Inspect source to establish implementation facts; read decisions or bounded
history when rationale is needed. Cite the authority supporting the claim and
retain unknowns. A source read can answer a code question without establishing
runtime behavior or the author's intent.

Old discussion conflicting with current canon is history. Code conflicting
with docs is **code/doc drift**: source is the best inspected implementation
fact but still not runtime proof. Fix an owned stale doc; otherwise return it
to its owner. With no recorded rationale, say `rationale not in canon`; never
present reconstructed intent as a decision.

Distinguish **changed docs** (contract moved), **broken harness** (the check
could not observe the product), and **product regression** (a valid check
observed the wrong result). See `RUN.md` when recording executed proof.

For authoring, use `SPECS.md`. Keep current behavior and rationale in their
owning documents; scratch and execution transcripts are not another canon.
