import { useState } from "react";
import { Button, Select, TextInput } from "@/components/ui/controls";
import { SectionLabel } from "@/components/ui/page";
import { useFeedback, useImprovements, useImprovementUpdate } from "@/lib/queries";
import type { FeedbackDoc, FeedbackImprovement } from "@/types/domain";

export function improvementState(p: FeedbackImprovement): string {
  return `${p.review.decision} · ${p.application ? `applied: ${p.application.reference}` : "unapplied"} · ${p.measurement.outcome}`;
}
export async function reviewImprovementBatch(
  proposals: FeedbackImprovement[], decision: FeedbackImprovement["review"]["decision"], reason: string,
  update: (p: FeedbackImprovement) => Promise<unknown>,
): Promise<Record<string, string>> {
  const outcomes: Record<string, string> = {};
  for (const p of proposals) {
    try {
      if (!reason.trim()) throw new Error("A review reason is required");
      await update({ ...p, review: { decision, reason, actor: "operator", time: new Date().toISOString() } });
      outcomes[p.id] = "Saved";
    } catch (e) { outcomes[p.id] = e instanceof Error ? e.message : String(e); }
  }
  return outcomes;
}

export function ImprovementReview({ projectId }: { projectId: string }) {
  const query = useImprovements(projectId);
  const feedback = useFeedback(projectId);
  const update = useImprovementUpdate(projectId);
  const [selected, setSelected] = useState<string[]>([]);
  const [decision, setDecision] = useState<FeedbackImprovement["review"]["decision"]>("accepted");
  const [reason, setReason] = useState("");
  const [outcomes, setOutcomes] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [editor, setEditor] = useState<FeedbackImprovement | null>(null);
  const runBatch = async () => {
    setBusy(true);
    try { setOutcomes(await reviewImprovementBatch((query.data ?? []).filter((p) => selected.includes(p.id)), decision, reason, update.mutateAsync)); }
    finally { setBusy(false); }
  };
  const saveEdit = async () => {
    if (!editor) return;
    setBusy(true);
    try {
      const error = improvementEvidenceError(editor);
      if (error) throw new Error(error);
      await update.mutateAsync(editor);
      setOutcomes((old) => ({ ...old, [editor.id]: "Saved" })); setEditor(null);
    } catch (e) { setOutcomes((old) => ({ ...old, [editor.id]: e instanceof Error ? e.message : String(e) })); }
    finally { setBusy(false); }
  };
  return <section className="space-y-3" aria-label="Improvements">
    <SectionLabel>Improvements</SectionLabel>
    <p className="text-[12px] text-faint">Review, application, and measured effect are separate. Recording a decision does not dispatch work.</p>
    {query.error && <p role="alert">{query.error.message}</p>}
    {query.isPending && <p>Loading improvements…</p>}
    {query.data?.length === 0 && <p className="text-[12px] text-faint">No proposals. Create one with tusker feedback improvement add --file.</p>}
    <div className="flex flex-wrap gap-2">
      <Select aria-label="Batch decision" value={decision} onChange={(e) => setDecision(e.target.value as typeof decision)}>
        {["accepted", "rejected", "deferred", "pending"].map((d) => <option key={d}>{d}</option>)}
      </Select>
      <TextInput aria-label="Review reason" placeholder="Review reason" value={reason} onChange={(e) => setReason(e.target.value)} />
      <Button disabled={busy || !selected.length || !reason.trim()} onClick={runBatch}>Review selected ({selected.length})</Button>
    </div>
    {(query.data ?? []).map((p) => <article key={p.id} className="rounded-lg border border-line p-3 text-[12px]">
      <label className="flex gap-2"><input type="checkbox" aria-label={`Select ${p.topic}`} checked={selected.includes(p.id)} onChange={(e) => setSelected((old) => e.target.checked ? [...old, p.id] : old.filter((id) => id !== p.id))} /><strong>{p.topic}</strong></label>
      <p>{improvementState(p)}</p>
      {outcomes[p.id] && <p role="status">{outcomes[p.id]}</p>}
      <details><summary>Evidence and proposal</summary>
        <ImprovementEvidence proposal={p} feedback={feedback.data ?? []} />
        <Button disabled={busy} onClick={() => setEditor(structuredClone(p))}>Edit proposal / record evidence</Button>
      </details>
      {editor?.id === p.id && <div className="mt-3 space-y-2">
        {(["topic", "problem", "uncertainties", "expectedImpact", "smallestChange", "scope", "qualityGuardrail", "measurementPlan"] as const).map((field) => <label key={field} className="block">{({ topic: "Topic", problem: "Problem", uncertainties: "Uncertainties", expectedImpact: "Expected impact", smallestChange: "Smallest change", scope: "Governing scope", qualityGuardrail: "Quality guardrail", measurementPlan: "Measurement plan" })[field]}
          <TextInput className="block w-full" value={editor[field]} onChange={(e) => setEditor({ ...editor, [field]: e.target.value })} />
        </label>)}
        <label className="block">Application evidence (task, commit, or configuration reference)
          <TextInput className="block w-full" value={editor.application?.reference ?? ""} onChange={(e) => setEditor({ ...editor, application: e.target.value ? { reference: e.target.value, actor: "operator", time: new Date().toISOString() } : undefined })} />
        </label>
        <label className="block">Measured effect <Select value={editor.measurement.outcome} onChange={(e) => setEditor({ ...editor, measurement: { ...editor.measurement, outcome: e.target.value as FeedbackImprovement["measurement"]["outcome"] } })}>
          {["not_measured", "improved", "regressed", "inconclusive"].map((outcome) => <option key={outcome}>{outcome}</option>)}
        </Select></label>
        {(["report", "rubric", "cohort"] as const).map((field) => <label className="block" key={field}>{({ report: "Measurement report reference", rubric: "Quality rubric reference", cohort: "Compared cohort reference" })[field]}
          <TextInput className="block w-full" value={editor.measurement[field] ?? ""} onChange={(e) => setEditor({ ...editor, measurement: { ...editor.measurement, [field]: e.target.value } })} />
        </label>)}
        {improvementEvidenceError(editor) && <p role="alert">{improvementEvidenceError(editor)}</p>}
        <Button disabled={busy || Boolean(improvementEvidenceError(editor))} onClick={saveEdit}>Save proposal and evidence</Button><Button disabled={busy} onClick={() => setEditor(null)}>Cancel</Button>
      </div>}

    </article>)}
  </section>;
}

export function improvementEvidenceError(p: FeedbackImprovement): string | undefined {
 if (p.measurement.outcome !== "not_measured" && (!p.measurement.report?.trim() || !p.measurement.rubric?.trim() || !p.measurement.cohort?.trim())) return "Measured effect requires report, rubric, and cohort references.";
 return undefined;
}
export function ImprovementEvidence({ proposal: p, feedback }: { proposal: FeedbackImprovement; feedback: FeedbackDoc[] }) {
 return <div>
  <p>{p.problem}</p><ul>{p.examples.map((example, i) => <li key={i}>{example}</li>)}</ul>
  <p>Uncertainties: {p.uncertainties}</p><p>Expected impact: {p.expectedImpact}</p>
  <p>Smallest change: {p.smallestChange}</p><p>Scope: {p.scope}</p>
  <p>Quality guardrail: {p.qualityGuardrail}</p><p>Measurement plan: {p.measurementPlan}</p>
  <p>Review: {p.review.actor} {p.review.time} {p.review.reason}</p>
  <p>Effect evidence: {p.measurement.report || "No measurement report"} {p.measurement.rubric} {p.measurement.cohort}</p>
  <ul>{p.sources.map((source, i) => {
    const note = feedback.find((n) => n.relativePath === source.ref);
    return <li key={i}><details><summary>{source.kind}: {source.ref}{source.missing ? " — missing/deleted source" : ""}</summary>
      {note ? <><p>{note.friction}</p><p>{note.productIdea}</p></> : <p>{source.kind === "note" ? "Source unavailable; citation retained." : "Artifact reference retained; evaluator findings require independent review."}</p>}
    </details></li>;
  })}</ul>
 </div>;
}
