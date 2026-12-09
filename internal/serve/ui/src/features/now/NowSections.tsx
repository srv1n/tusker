import { useState, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { CircleCheck, CirclePlay, GitBranch, GitMerge, Hand, Pencil } from "lucide-react";
import { relativeTime } from "@/lib/time";
import { cn } from "@/lib/cn";
import type { NowLanded, NowNeed, NowTask } from "./types";

/*
  The three "what is happening" lists, shared by Work › Now and the Inbox.
  They mirror cmd/tusker/inflight.go and now_needs.go: the server decides what
  is in flight, what landed and what needs a person; these only word it.
*/

const ago = (iso?: string) => (iso ? relativeTime(iso) : "");

/** The reason a task is in flight, with a live age: "commit 24m ago on dpr-0014c". */
export function evidenceText(task: Pick<NowTask, "source" | "detail" | "actor" | "since" | "reason">): string {
  const when = ago(task.since);
  const actor = task.actor || "unknown";
  switch (task.source) {
    case "run": return `run by ${actor}, started ${when}`;
    case "status": return `in progress, ${actor}, ${when}`;
    case "claim": return `claimed by ${actor} ${when}`;
    case "commit": return task.detail ? `commit ${when} on ${task.detail}` : `commit ${when}`;
    case "worktree": return `worktree ${task.detail ?? ""}, touched ${when}`;
    case "edit": return task.detail === "uncommitted" ? `task file edited ${when}, uncommitted` : `task edited by ${actor} ${when}`;
  }
  return task.reason ?? when;
}

const EVIDENCE_ICON: Record<string, ReactNode> = {
  commit: <GitBranch size={13} aria-hidden="true" />,
  worktree: <GitBranch size={13} aria-hidden="true" />,
  edit: <Pencil size={13} aria-hidden="true" />,
};

export function TaskIdLink({ projectId, id, className }: { projectId: string; id: string; className?: string }) {
  return (
    <Link to="/p/$projectId/tasks/$taskId" params={{ projectId, taskId: id }} className={cn("font-mono text-[11.5px] text-info hover:underline", className)}>
      {id}
    </Link>
  );
}

function UnitLink({ projectId, id }: { projectId: string; id?: string }) {
  if (!id) return null;
  return (
    <Link to="/p/$projectId/now/$unitId" params={{ projectId, unitId: id }} className="flex-none rounded border border-line px-1.5 py-px font-mono text-[10.5px] text-faint hover:border-ink/40 hover:text-ink">
      {id}
    </Link>
  );
}

export function SectionHeading({ title, count, detail }: { title: string; count?: number; detail?: ReactNode }) {
  return (
    <h2 className="mb-1.5 flex items-baseline gap-2 text-[13px] font-semibold text-ink">
      {title}
      {count !== undefined && <span className="font-mono text-[12px] font-normal text-muted">{count}</span>}
      {detail && <span className="text-[12px] font-normal text-faint">{detail}</span>}
    </h2>
  );
}

const LIST = "overflow-hidden rounded-lg border border-line bg-raised divide-y divide-line-soft";

/** Every task being worked on now, with the evidence that says so. */
export function InFlightList({ projectId, tasks, activeHours, limit }: { projectId: string; tasks: NowTask[]; activeHours?: number; limit?: number }) {
  const [all, setAll] = useState(false);
  const shown = limit && !all ? tasks.slice(0, limit) : tasks;
  return (
    <section aria-label="In flight" data-now-section="in-flight" className="mb-5">
      <SectionHeading title="In flight" count={tasks.length} detail={`runs, claims, and commits, worktrees or task edits in the last ${activeHours || 12}h`} />
      {tasks.length === 0 ? (
        <p className="rounded-lg border border-dashed border-line px-3 py-2.5 text-[12.5px] text-muted">
          Nothing in flight: no run, claim, commit, worktree or task edit in the last {activeHours || 12} hours.
        </p>
      ) : (
        <ul className={LIST}>
          {shown.map((task) => (
            <li key={task.id} data-now-inflight={task.id} data-now-source={task.source} className="flex min-w-0 items-baseline gap-2.5 px-3 py-1.5 text-[12.5px]">
              <span className="relative top-[2px] flex-none text-info">{EVIDENCE_ICON[task.source ?? ""] ?? <CirclePlay size={13} aria-hidden="true" />}</span>
              <TaskIdLink projectId={projectId} id={task.id} className="w-[88px] flex-none" />
              <span className="min-w-0 flex-1 truncate text-ink" title={task.title}>{task.title}</span>
              <UnitLink projectId={projectId} id={task.wave || task.epic} />
              <span className="w-[260px] flex-none truncate text-right text-[12px] text-muted" title={task.since}>{evidenceText(task)}</span>
            </li>
          ))}
        </ul>
      )}
      {limit && tasks.length > limit && (
        <button type="button" onClick={() => setAll(!all)} className="mt-1.5 text-[12px] text-info hover:underline">
          {all ? "Show fewer" : `Show all ${tasks.length}`}
        </button>
      )}
    </section>
  );
}

const NEED_LABEL: Record<NowNeed["kind"], string> = {
  gate: "Your action",
  question: "Question",
  permission: "Permission",
  rework: "Stuck in rework",
  failed: "Run failed",
  review: "Review",
  escalation: "Escalation",
};

const NEED_TONE: Record<NowNeed["kind"], string> = {
  gate: "bg-warn-soft text-warn",
  question: "bg-warn-soft text-warn",
  permission: "bg-warn-soft text-warn",
  rework: "bg-fail-soft text-fail",
  failed: "bg-fail-soft text-fail",
  review: "bg-info-soft text-info",
  escalation: "bg-fail-soft text-fail",
};

/** Everything waiting on a person; each row says in plain words what to do. */
export function NeedsYouList({ projectId, needs, limit, title = "Needs you" }: { projectId: string; needs: NowNeed[]; limit?: number; title?: string }) {
  const [all, setAll] = useState(false);
  const shown = limit && !all ? needs.slice(0, limit) : needs;
  const counts = needs.reduce<Record<string, number>>((acc, need) => ({ ...acc, [need.kind]: (acc[need.kind] ?? 0) + 1 }), {});
  const summary = Object.entries(counts).map(([kind, n]) => `${n} ${NEED_LABEL[kind as NowNeed["kind"]].toLowerCase()}`).join(" · ");
  return (
    <section aria-label={title} data-now-section="needs-you" className="mb-5">
      <SectionHeading title={title} count={needs.length} detail={summary} />
      {needs.length === 0 ? (
        <p className="rounded-lg border border-dashed border-line px-3 py-2.5 text-[12.5px] text-muted">Nothing is waiting on you.</p>
      ) : (
        <ul className={LIST}>
          {shown.map((need) => (
            <li key={need.id} data-now-need={need.kind} className="grid grid-cols-[112px_minmax(0,1fr)] gap-x-3 px-3 py-2 text-[12.5px]">
              <span className={cn("inline-flex h-fit w-fit items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium leading-none", NEED_TONE[need.kind])}>
                <Hand size={11} aria-hidden="true" />
                {NEED_LABEL[need.kind]}
              </span>
              <div className="min-w-0">
                <div className="flex min-w-0 items-baseline gap-2">
                  {need.taskId && <TaskIdLink projectId={projectId} id={need.taskId} className="flex-none" />}
                  <span className="min-w-0 flex-1 truncate text-ink" title={need.title}>{need.title}</span>
                  {need.since && <span className="flex-none text-[11.5px] text-faint">{ago(need.since)}</span>}
                </div>
                <p data-now-need-text className="mt-0.5 line-clamp-2 text-[12.5px] leading-[18px] text-ink-soft" title={need.need}>{need.need}</p>
              </div>
            </li>
          ))}
        </ul>
      )}
      {limit && needs.length > limit && (
        <button type="button" onClick={() => setAll(!all)} className="mt-1.5 text-[12px] text-info hover:underline">
          {all ? "Show fewer" : `Show all ${needs.length}`}
        </button>
      )}
    </section>
  );
}

/** What landed in the last day: closes, and merges or commits on the default branch. */
export function LandedList({ projectId, rows, limit }: { projectId: string; rows: NowLanded[]; limit?: number }) {
  const [all, setAll] = useState(false);
  if (rows.length === 0) return null;
  const shown = limit && !all ? rows.slice(0, limit) : rows;
  const how = (row: NowLanded) =>
    row.how === "closed" ? `closed ${ago(row.at)}` : row.how === "merged" ? `merged ${row.detail ?? ""} ${ago(row.at)}` : `commit on ${row.detail ?? "main"} ${ago(row.at)}`;
  return (
    <section aria-label="Landed today" data-now-section="landed" className="mb-5">
      <SectionHeading title="Landed today" count={rows.length} detail="closed, or merged to the default branch, in the last 24h" />
      <ul className={LIST}>
        {shown.map((row) => (
          <li key={row.id} data-now-landed={row.id} className="flex min-w-0 items-baseline gap-2.5 px-3 py-1.5 text-[12.5px]">
            <span className="relative top-[2px] flex-none text-pass">{row.how === "closed" ? <CircleCheck size={13} aria-hidden="true" /> : <GitMerge size={13} aria-hidden="true" />}</span>
            <TaskIdLink projectId={projectId} id={row.id} className="w-[88px] flex-none" />
            <span className="min-w-0 flex-1 truncate text-ink" title={row.title}>{row.title}</span>
            {row.open && <span className="flex-none text-[11px] text-faint">still open</span>}
            <UnitLink projectId={projectId} id={row.epic} />
            <span className="w-[200px] flex-none truncate text-right text-[12px] text-muted" title={row.at}>{how(row)}</span>
          </li>
        ))}
      </ul>
      {limit && rows.length > limit && (
        <button type="button" onClick={() => setAll(!all)} className="mt-1.5 text-[12px] text-info hover:underline">
          {all ? "Show fewer" : `Show all ${rows.length}`}
        </button>
      )}
    </section>
  );
}
