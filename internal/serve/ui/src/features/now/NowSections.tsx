import { useState, type ReactNode } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { FoldToggle } from "@/components/ui/lifecycle";
import { TASK_ROW_CLASS, useTaskRow } from "@/features/workbench/inspector/taskPanel";
import { CircleCheck, CirclePlay, GitBranch, GitMerge, Hand, Pencil } from "lucide-react";
import { relativeTime } from "@/lib/time";
import { cn } from "@/lib/cn";
import type { NowLanded, NowNeed, NowTask, NowView } from "./types";

/*
  The three "what is happening" lists, shared by Work › Now and the Inbox.
  They mirror cmd/tusker/inflight.go and now_needs.go: the server decides what
  is in flight, what landed and what needs a person; these only word it.
  Every row opens its ticket in the slide-over (taskPanel.tsx).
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

/** A task id inside a clickable row: the row opens it, so it is not a link of its own. */
export function TaskIdText({ id, className }: { id: string; className?: string }) {
  return <span className={cn("font-mono text-[11.5px] text-info", className)}>{id}</span>;
}

/** Tabs whose choice lives in the URL (?tab=), so reloads and links keep it. */
export function UrlTabs<K extends string>({ label, tabs, current }: { label: string; tabs: { key: K; label: string; count?: number }[]; current: K }) {
  const navigate = useNavigate();
  return (
    <div role="tablist" aria-label={label} className="mb-4 flex flex-wrap gap-1 border-b border-line">
      {tabs.map((tab) => {
        const selected = tab.key === current;
        return (
          <button
            key={tab.key}
            type="button"
            role="tab"
            aria-selected={selected}
            data-tab={tab.key}
            onClick={() => void navigate({ to: ".", search: ((prev: Record<string, unknown>) => ({ ...prev, tab: tab.key })) as never })}
            className={cn(
              "-mb-px flex items-baseline gap-1.5 border-b-2 px-3 py-2 text-[13px] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/40",
              selected ? "border-ink font-semibold text-ink" : "border-transparent text-muted hover:text-ink",
            )}
          >
            {tab.label}
            {tab.count !== undefined && <span className="font-mono text-[11.5px] font-normal text-faint">{tab.count}</span>}
          </button>
        );
      })}
    </div>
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
  const row = useTaskRow();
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
            <li key={task.id} data-now-inflight={task.id} data-now-source={task.source} {...row(task.id)} className={cn("flex min-w-0 items-baseline gap-2.5 px-3 py-1.5 text-[12.5px]", TASK_ROW_CLASS)}>
              <span className="relative top-[2px] flex-none text-info">{EVIDENCE_ICON[task.source ?? ""] ?? <CirclePlay size={13} aria-hidden="true" />}</span>
              <TaskIdText id={task.id} className="w-[88px] flex-none" />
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

/** One row per task and category: three gates on one task are one row with three lines. */
export interface NeedGroup {
  key: string;
  category: NowNeed["category"];
  kind: NowNeed["kind"];
  taskId?: string;
  title: string;
  since?: string;
  dormant: boolean;
  needs: NowNeed[];
}

export function needCategory(need: NowNeed): "action" | "review" | "escalation" {
  return need.category ?? (need.kind === "review" || need.kind === "escalation" ? need.kind : "action");
}

export function groupNeeds(needs: NowNeed[]): NeedGroup[] {
  const groups = new Map<string, NeedGroup>();
  for (const need of needs) {
    const category = needCategory(need);
    const key = `${category}|${(need.taskId ?? need.id).toUpperCase()}`;
    const group = groups.get(key);
    if (!group) {
      groups.set(key, { key, category, kind: need.kind, taskId: need.taskId, title: need.title, since: need.since, dormant: !!need.dormant, needs: [need] });
      continue;
    }
    group.needs.push(need);
    group.dormant = group.dormant && !!need.dormant;
    if (need.since && (!group.since || need.since > group.since)) group.since = need.since;
  }
  return [...groups.values()];
}

function NeedRow({ group }: { group: NeedGroup }) {
  const row = useTaskRow();
  const opener = group.taskId ? row(group.taskId) : {};
  const many = group.needs.length > 1;
  return (
    <li data-now-need={group.kind} data-now-need-group={group.key} {...opener} className={cn("grid grid-cols-[112px_minmax(0,1fr)] gap-x-3 px-3 py-2 text-[12.5px]", group.taskId && TASK_ROW_CLASS)}>
      <span className={cn("inline-flex h-fit w-fit items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium leading-none", NEED_TONE[group.kind])}>
        <Hand size={11} aria-hidden="true" />
        {NEED_LABEL[group.kind]}
      </span>
      <div className="min-w-0">
        <div className="flex min-w-0 items-baseline gap-2">
          {group.taskId && <TaskIdText id={group.taskId} className="flex-none" />}
          <span className="min-w-0 flex-1 truncate text-ink" title={group.title}>{group.title}</span>
          {many && <span className="flex-none text-[11.5px] text-muted">{group.needs.length} {group.kind === "gate" ? "gates" : "items"}</span>}
          {group.since && <span className="flex-none text-[11.5px] text-faint">{ago(group.since)}</span>}
        </div>
        {many ? (
          <ul className="mt-1 space-y-0.5 border-l border-line pl-2.5">
            {group.needs.map((need) => (
              <li key={need.id} data-now-need-line={need.gateId ?? need.id} className="flex min-w-0 items-baseline gap-2">
                {need.gateId && <span className="flex-none font-mono text-[10.5px] text-faint">{need.gateId}</span>}
                <span data-now-need-text className="min-w-0 truncate leading-[18px] text-ink-soft" title={need.need}>{need.need}</span>
              </li>
            ))}
          </ul>
        ) : (
          <p data-now-need-text className="mt-0.5 line-clamp-2 text-[12.5px] leading-[18px] text-ink-soft" title={group.needs[0]?.need}>{group.needs[0]?.need}</p>
        )}
      </div>
    </li>
  );
}

/**
 * Everything waiting on a person, one row per task, each saying in plain words
 * what to do. Dormant reviews and escalations (untouched 14+ days) stay behind
 * the "N dormant" link and out of the count.
 */
export function NeedsYouList({ needs, limit, title = "Needs you", dormantDays = 14, empty = "Nothing is waiting on you." }: { projectId?: string; needs: NowNeed[]; limit?: number; title?: string; dormantDays?: number; empty?: string }) {
  const [all, setAll] = useState(false);
  const [showDormant, setShowDormant] = useState(false);
  const groups = groupNeeds(needs);
  const live = groups.filter((group) => !group.dormant);
  const dormant = groups.filter((group) => group.dormant);
  const shown = limit && !all ? live.slice(0, limit) : live;
  const counts = live.reduce<Record<string, number>>((acc, group) => ({ ...acc, [group.kind]: (acc[group.kind] ?? 0) + 1 }), {});
  const summary = Object.entries(counts).map(([kind, n]) => `${n} ${NEED_LABEL[kind as NowNeed["kind"]].toLowerCase()}`).join(" · ");
  return (
    <section aria-label={title} data-now-section="needs-you" className="mb-5">
      <SectionHeading title={title} count={live.length} detail={Object.keys(counts).length > 1 ? summary : undefined} />
      {live.length === 0 ? (
        <p className="rounded-lg border border-dashed border-line px-3 py-2.5 text-[12.5px] text-muted">{empty}</p>
      ) : (
        <ul className={LIST}>
          {shown.map((group) => <NeedRow key={group.key} group={group} />)}
        </ul>
      )}
      {limit && live.length > limit && (
        <button type="button" onClick={() => setAll(!all)} className="mt-1.5 text-[12px] text-info hover:underline">
          {all ? "Show fewer" : `Show all ${live.length}`}
        </button>
      )}
      {dormant.length > 0 && (
        <div className="mt-2">
          <FoldToggle open={showDormant} onToggle={() => setShowDormant(!showDormant)} data-needs-dormant-toggle="">
            {dormant.length} dormant
            <span className="text-faint">· untouched {dormantDays}+ days, not counted</span>
          </FoldToggle>
          {showDormant && (
            <ul data-needs-dormant className={cn(LIST, "mt-1.5 opacity-80")}>
              {dormant.map((group) => <NeedRow key={group.key} group={group} />)}
            </ul>
          )}
        </div>
      )}
    </section>
  );
}

/** What landed in the last day: closes, and merges or commits on the default branch. */
export function landedText(row: NowLanded): string {
  return row.how === "closed" ? `closed ${ago(row.at)}` : row.how === "merged" ? `merged ${row.detail ?? ""} ${ago(row.at)}` : `commit on ${row.detail ?? "main"} ${ago(row.at)}`;
}

export function LandedList({ projectId, rows, limit, empty }: { projectId: string; rows: NowLanded[]; limit?: number; empty?: string }) {
  const [all, setAll] = useState(false);
  const rowProps = useTaskRow();
  if (rows.length === 0) return empty ? <p className="rounded-lg border border-dashed border-line px-3 py-2.5 text-[12.5px] text-muted">{empty}</p> : null;
  const shown = limit && !all ? rows.slice(0, limit) : rows;
  const how = landedText;
  return (
    <section aria-label="Landed today" data-now-section="landed" className="mb-5">
      <SectionHeading title="Landed today" count={rows.length} detail="closed, or merged to the default branch, in the last 24h" />
      <ul className={LIST}>
        {shown.map((row) => (
          <li key={row.id} data-now-landed={row.id} {...rowProps(row.id)} className={cn("flex min-w-0 items-baseline gap-2.5 px-3 py-1.5 text-[12.5px]", TASK_ROW_CLASS)}>
            <span className="relative top-[2px] flex-none text-pass">{row.how === "closed" ? <CircleCheck size={13} aria-hidden="true" /> : <GitMerge size={13} aria-hidden="true" />}</span>
            <TaskIdText id={row.id} className="w-[88px] flex-none" />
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

/**
 * Why the Now or Inbox screen lists a task, for the top of its slide-over:
 * the in-flight evidence, the landing, and what each of its gates needs.
 */
export function nowTaskContext(view: NowView | undefined) {
  return (taskId: string): ReactNode => {
    if (!view) return null;
    const lines: ReactNode[] = [];
    const flying = view.inFlight?.find((task) => task.id === taskId);
    if (flying) lines.push(<div key="flight" data-context="in-flight"><span className="font-medium text-ink">In flight:</span> {evidenceText(flying)}</div>);
    const landed = view.landed?.find((row) => row.id === taskId);
    if (landed) lines.push(<div key="landed" data-context="landed"><span className="font-medium text-ink">Landed today:</span> {landedText(landed)}{landed.open ? ", still open" : ""}</div>);
    for (const need of view.needsYou ?? []) {
      if (need.taskId?.toUpperCase() !== taskId.toUpperCase()) continue;
      lines.push(<div key={need.id} data-context="need"><span className="font-medium text-ink">{NEED_LABEL[need.kind]}{need.gateId ? ` ${need.gateId}` : ""}:</span> {need.need}{need.dormant ? " (dormant)" : ""}</div>);
    }
    return lines.length ? <>{lines}</> : null;
  };
}
