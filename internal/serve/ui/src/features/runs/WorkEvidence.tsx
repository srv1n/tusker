import { useState } from "react";
import { useAttempt, useWorkMeasurement } from "@/lib/queries";
import { ApiError } from "@/lib/api";
import type { EvidenceCard, WorkMeasurementSource, WorkMeasurementSummary, WorkMeasurementValue } from "@/types/domain";

export function measurementMatches(data: WorkMeasurementSummary, projectId: string, taskId: string): boolean {
 return data.measurement.project_id === projectId && data.measurement.tasks.length === 1 && data.measurement.tasks[0]?.task_id === taskId;
}
export function metricLabel(value?: WorkMeasurementValue): string {
 if (!value || value.value === null || !Number.isFinite(value.value)) return `unknown · ${value?.availability ?? "missing"}${value?.reason ? ` · ${value.reason}` : ""}`;
 return `${value.value.toLocaleString()} · ${value.availability}${value.reason ? ` · ${value.reason}` : ""}`;
}
export function evidenceHref(card: EvidenceCard): string | undefined {
 return card.availability === "available" && card.href && (/^https?:\/\//i.test(card.href) || card.href.startsWith("/p/")) ? card.href : undefined;
}
function Source({ source }: { source: WorkMeasurementSource }) {
 return <span className="block break-all font-mono text-[10px] text-faint">{source.file}{source.start_line ? `:${source.start_line}` : ""}{source.event_id ? ` · ${source.event_id}` : ""}{source.turn_id ? ` · turn ${source.turn_id}` : ""} · {source.availability}{source.reason ? ` · ${source.reason}` : ""}</span>;
}
export function WorkEvidence({ projectId, taskId }: { projectId: string; taskId: string }) {
 return <WorkEvidenceRead key={`${projectId}:${taskId}`} projectId={projectId} taskId={taskId} />;
}
function WorkEvidenceRead({ projectId, taskId }: { projectId: string; taskId: string }) {
 const [offset, setOffset] = useState(0);
 const [attemptId, setAttemptId] = useState<string>();
 const query = useWorkMeasurement(taskId, projectId, offset);
 const detail = useAttempt(attemptId, projectId);
 const data = query.data && measurementMatches(query.data, projectId, taskId) ? query.data : undefined;
 const errorState = query.error instanceof ApiError ? (query.error.status === 403 ? "denied" : query.error.status === 404 ? "missing" : query.error.status === 501 ? "unsupported" : "unavailable") : "unavailable";
 return <section className="my-6 rounded-[10px] border border-line bg-raised p-4" aria-label="Work evidence">
  <h3 className="mb-3 text-[12px] font-semibold">Work evidence</h3>
  {query.isPending && <p role="status">Loading evidence…</p>}
  {query.isError && <p role="status">Evidence {errorState}. {query.error.message} <button type="button" onClick={() => void query.refetch()}>Retry</button></p>}
  {data && <>
   {(query.isFetching || query.isError) && <p className="text-[11px] text-faint">{query.isFetching ? "Refreshing" : "Stale"} evidence · captured {data.measurement.captured_at}</p>}
   <p className="text-[11px] text-faint">Captured {data.measurement.captured_at} · attempts {data.collectedAttempts ? offset + 1 : 0}–{Math.min(offset + data.limit, data.collectedAttempts)} of {data.collectedAttempts} collected (bounded)</p>
   <WorkEvidenceSummary data={data} onSelectAttempt={setAttemptId} />
   <div className="mt-3 flex gap-3 text-[11px]"><button type="button" disabled={offset === 0 || query.isFetching} onClick={() => { setAttemptId(undefined); setOffset(Math.max(0, offset - 25)); }}>Previous attempts</button><button type="button" disabled={offset + data.limit >= data.collectedAttempts || query.isFetching} onClick={() => { setAttemptId(undefined); setOffset(offset + 25); }}>Next attempts</button></div>
  </>}
  {attemptId && <div className="mt-3 border-t border-line pt-3 text-[11px]" aria-label="Selected attempt evidence">
   {detail.isPending && <p>Loading authorized attempt detail…</p>}
   {detail.isError && <p>Attempt detail unavailable: {detail.error.message}</p>}
   {detail.data && detail.data.projectId === projectId && detail.data.taskId === taskId && detail.data.id === attemptId && <><p>{detail.data.logsSummary || detail.data.finalSummary || "Conversation excerpts not captured; source references remain above."}</p><p>{detail.data.events.length} bounded timeline events · {detail.data.turns.length} captured turns</p>{detail.data.pullRequestUrl && /^https?:\/\//i.test(detail.data.pullRequestUrl) && <a href={detail.data.pullRequestUrl}>Recorded change / pull request</a>}</>}
  </div>}
 </section>;
}
export function WorkEvidenceSummary({ data, onSelectAttempt }: { data: WorkMeasurementSummary; onSelectAttempt?: (id: string) => void }) {
 const task = data.measurement.tasks[0];
 return <div className="space-y-3 text-[11px]">
  <p>{data.measurement.complete ? "Collected coverage complete" : "Incomplete coverage"} · task {task?.task_id} · recorded state {task?.state ?? "unknown"}. Attempt success does not establish acceptance.</p>
  <dl className="grid gap-2 sm:grid-cols-3">{[["Tokens", data.metrics.tokens], ["Human turns (proxy, not minutes)", data.metrics.human_turns], ["Calendar seconds (not active work)", data.metrics.calendar_seconds], ["Active seconds", data.metrics.active_seconds], ["Waiting seconds", data.metrics.waiting_seconds], ["Estimated API-equivalent USD (not charges)", data.metrics.api_equivalent_usd]].map(([label, value]) => <div key={String(label)}><dt className="text-faint">{String(label)}</dt><dd>{metricLabel(value as WorkMeasurementValue)}{(value as WorkMeasurementValue)?.sources?.map((source, i) => <Source key={i} source={source} />)}</dd></div>)}</dl>
  <p className="text-faint">{[...(data.measurement.diagnostics ?? []), ...(task?.diagnostics ?? [])].join(" · ")}</p>
  {!task?.attempts?.length && <p>No managed attempts observed. Usage and outcome remain unknown.</p>}
  {task?.attempts?.map(attempt => <details key={attempt.attempt_id} className="border-t border-line-soft pt-2"><summary className="cursor-pointer">{attempt.attempt_id} · {attempt.outcome || "unknown"} · {attempt.finished_at ? "finished" : "unfinished / ongoing"}</summary><div className="mt-2 space-y-2">
   <p>{attempt.provider || "provider unknown"} · {attempt.model || "model unknown"} · effort {attempt.effort || "unknown"} · {attempt.attribution.state} ({attempt.attribution.basis}, {attempt.attribution.confidence})</p>
   <p>{attempt.started_at || "start unknown"} → {attempt.finished_at || "finish unknown"}</p>
   <p>Effective configuration: {attempt.configuration.availability} · {attempt.configuration.reason || "recorded source"}</p><Source source={attempt.configuration} />
   {attempt.usage?.map(usage => <div key={usage.id}>Usage {usage.id}: {metricLabel(usage.total_tokens)}{usage.sources?.map((source, i) => <Source key={i} source={source} />)}</div>)}
   {attempt.sources?.map((source, i) => <Source key={i} source={source} />)}
   <p className="text-faint">{attempt.diagnostics?.join(" · ")}</p><button type="button" onClick={() => onSelectAttempt?.(attempt.attempt_id)}>Read bounded attempt evidence</button>
  </div></details>)}
  <div><h4>Artifacts / changes</h4>{!data.evidence.length && <p>No artifact cards recorded.</p>}{data.evidence.map(card => <p key={card.id}>{evidenceHref(card) ? <a className="text-info underline" href={evidenceHref(card)}>{card.label}</a> : card.label} · {card.availability} · <span className="break-all">{card.ref}</span></p>)}</div>
  <div><h4>Recorded checks</h4>{!data.verification.length && <p>No checks recorded; acceptance unknown.</p>}{data.verification.map(check => <p key={check.id}>{check.command} · {check.result} {check.detail}</p>)}</div>
  <div><h4>Corrections / follow-up annotations</h4><p className="text-faint">These annotations do not edit the transcript or acceptance result. Send feedback from the task contract to preserve task identity.</p>{!data.corrections.length && <p>No linked annotations observed.</p>}{data.corrections.map(note => <details key={note.relativePath}><summary>{note.actor || "author unknown"} · {note.date || "time unknown"} · {note.context}</summary><p>{note.friction}</p><p>{note.productIdea}</p><span className="break-all font-mono">{note.relativePath}</span></details>)}</div>
 </div>;
}
