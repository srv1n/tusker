import { useState } from "react";
import { cardClass } from "@/components/ui/primitives";
import { TaskStateBadge } from "@/components/ui/chips";
import { FoldToggle } from "@/components/ui/lifecycle";
import { relativeTime } from "@/lib/time";
import type { RunSummary, TaskStateCode, WaveListItem } from "@/types/domain";

/** Waves group by their server-computed state, most urgent first (task-states spec rule 5). */
const GROUP_ORDER: TaskStateCode[] = ["blocked", "needs_input", "working", "in_review", "planned", "backlog", "done", "canceled"];

// Wave IDs are issued in sequence, so ID order is creation order.
const byId = (a: WaveListItem, b: WaveListItem) => a.id.localeCompare(b.id, undefined, { numeric: true });
// ponytail: the list API carries no created/updated date; newest-landed first, then ID. Add dates when the API sends them.
const byLanded = (a: WaveListItem, b: WaveListItem) => (b.landedAt ?? "").localeCompare(a.landedAt ?? "") || byId(b, a);

/** Admission waits the daemon records on a queued run ("dispatch waiting: …"). */
const dispatchWait = (error?: string | null) =>
  error && /^(dispatch waiting: |automation plan do_not_dispatch: waiting: )/.test(error) ? error.slice(error.lastIndexOf("waiting: ")) : undefined;

/**
 * One glanceable execution line: what is in flight, what the daemon runs or queues, and why the queue waits.
 * `inFlight` counts tasks with evidence of work (commits, worktrees, edits, claims) beyond daemon runs;
 * "Nothing running or queued" appears only when there is no evidence of any work.
 */
export function executionStatusLine(runs: RunSummary[], inFlight = 0): string {
  const live = runs.filter((run) => !run.terminal);
  const running = live.filter((run) => ["working", "quiet", "waiting_on_you"].includes(run.operatorState?.state ?? "")).length;
  const queued = live.filter((run) => run.operatorState?.state === "queued");
  if (!running && !queued.length && !inFlight) return "Nothing running or queued";
  const wait = queued.map((run) => dispatchWait(run.error)).find(Boolean);
  return [
    inFlight ? `${inFlight} in flight` : "",
    running ? `${running} running` : "",
    queued.length ? `${queued.length} queued` : "",
    wait ?? "",
  ].filter(Boolean).join(" · ");
}

export function WaveList({ waves, query, onOpenWave, loading, error }: {
  waves: WaveListItem[];
  query: string;
  onOpenWave: (id: string) => void;
  loading: boolean;
  error?: string;
}) {
  const [showDormant, setShowDormant] = useState(false);
  if (loading) return <p role="status" aria-label="Loading waves" className="text-[13px] text-muted">Loading waves…</p>;
  if (error) return <p role="alert" className="text-[13px] text-fail">Wave list unavailable. {error}</p>;
  const needle = query.trim().toLowerCase();
  const matches = waves.filter((wave) => `${wave.id} ${wave.title} ${wave.summary ?? ""}`.toLowerCase().includes(needle));
  const dormantCount = matches.filter((wave) => wave.dormant).length;
  const shown = showDormant ? matches : matches.filter((wave) => !wave.dormant);
  const groups = GROUP_ORDER.map((code) => {
    const rows = shown.filter((wave) => wave.state.state === code).sort(code === "done" ? byLanded : byId);
    return { code, title: rows[0]?.state.label ?? code, rows };
  }).filter((group) => group.rows.length > 0);
  return <div className="space-y-5">
    {groups.length === 0 ? <p className="text-[13px] text-muted">{waves.length ? (dormantCount > 0 && matches.length === dormantCount ? "No active waves." : "No waves match.") : "No waves yet."}</p> : null}
    {groups.map((group) => <section key={group.code} aria-label={group.title}>
      <h2 className="mb-1.5 text-[12px] font-medium text-muted">{group.title} · {group.rows.length}</h2>
      <ul className="grid gap-3 sm:grid-cols-2 xl:grid-cols-3">{group.rows.map((wave) => {
        const closed = wave.state.category === "closed";
        return <li key={wave.id} className="min-w-0">
          <button type="button" onClick={() => onOpenWave(wave.id)} aria-label={`Open wave ${wave.title}, ${wave.state.label}`} className={`${cardClass(true)} flex h-full w-full flex-col gap-2 p-4`}>
            <span className="flex w-full items-center gap-2">
              <span className="font-mono text-[11px] text-faint">{wave.id}</span>
              {wave.lastTouched ? <span data-wave-touched className="text-[11px] text-faint" title={wave.lastTouched}>{relativeTime(wave.lastTouched)}</span> : null}
              <TaskStateBadge state={wave.state} className="ml-auto" />
            </span>
            <span className={`line-clamp-2 text-[14px] font-semibold leading-5 ${closed ? "text-muted" : "text-ink"}`}>{wave.title}</span>
            {wave.state.reason ? <span className="text-[12px] text-muted">{wave.state.reason}</span> : null}
            {wave.summary ? <span className="line-clamp-2 text-[12.5px] leading-[18px] text-muted">{wave.summary}</span> : null}
            <span className="mt-auto flex w-full items-center gap-2.5 pt-1">
              <span className="h-1 flex-1 overflow-hidden rounded-full bg-panel" aria-hidden="true"><span className="block h-full bg-pass" style={{ width: `${wave.memberCount ? (wave.doneCount / wave.memberCount) * 100 : 0}%` }} /></span>
              <span className="font-mono text-[11px] text-muted" aria-label={`${wave.doneCount} of ${wave.memberCount} tasks done`}>{wave.doneCount}/{wave.memberCount}</span>
            </span>
          </button>
        </li>;
      })}</ul>
    </section>)}
    {dormantCount > 0 ? <FoldToggle open={showDormant} onToggle={() => setShowDormant(!showDormant)} data-wave-dormant-toggle="">{dormantCount} dormant</FoldToggle> : null}
  </div>;
}
