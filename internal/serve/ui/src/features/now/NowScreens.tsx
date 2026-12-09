import { useEffect, useState, type ReactNode } from "react";
import { Link, useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { ArrowLeft, ChevronDown, ChevronRight, Circle, CircleCheck, CirclePlay, Eye, Lock } from "lucide-react";
import { useNow, useNowUnit } from "@/lib/queries";
import { relativeTime } from "@/lib/time";
import { cn } from "@/lib/cn";
import { ArchivedSection, FoldToggle, ParkedReason } from "@/components/ui/lifecycle";
import { ProductEmpty, ProductLoading, ProductUnavailable } from "@/features/product/shared";
import { Shell, WorkTitle } from "@/features/workbench/integration/WorkExperience";
import { GRAPH_MAX_OPEN, NODE_H, NODE_W, graphReadable, isOpen, layoutGraph, shortIds } from "./nowGraph";
import { TASK_ROW_CLASS, TaskSlideOver, useTaskRow } from "@/features/workbench/inspector/taskPanel";
import { InFlightList, LandedList, NeedsYouList, SectionHeading, TaskIdText, UrlTabs, evidenceText, groupNeeds, nowTaskContext } from "./NowSections";
import type { NowNeeds, NowState, NowTask, NowUnit, NowUnitDetail } from "./types";

/** Re-render on a timer so "since 12m" keeps counting between data refreshes. */
function useTick(ms = 30_000) {
  const [, set] = useState(0);
  useEffect(() => {
    const timer = window.setInterval(() => set((n) => n + 1), ms);
    return () => window.clearInterval(timer);
  }, [ms]);
}

const ago = (iso?: string) => (iso ? relativeTime(iso) : "");
const age = (iso?: string) => ago(iso).replace(/ ago$/, "");

const STATE_LABEL: Record<NowState, string> = {
  running: "In flight", review: "Review", ready: "Ready", blocked: "Blocked", backlog: "Backlog", done: "Done", cancelled: "Cancelled",
};

const STATE_PILL: Record<NowState, string> = {
  running: "bg-info text-surface",
  review: "bg-warn-soft text-warn",
  ready: "border border-info/60 bg-surface text-info",
  blocked: "bg-fail-soft text-fail",
  backlog: "bg-active text-muted",
  done: "bg-pass-soft text-pass",
  cancelled: "bg-active text-faint line-through",
};

const STATE_VAR: Record<NowState, { fill: string; stroke: string }> = {
  running: { fill: "var(--color-info)", stroke: "var(--color-info)" },
  review: { fill: "var(--color-warn-soft)", stroke: "var(--color-warn)" },
  ready: { fill: "var(--color-accent-soft)", stroke: "var(--color-accent)" },
  blocked: { fill: "var(--color-fail-soft)", stroke: "var(--color-fail)" },
  backlog: { fill: "var(--color-active)", stroke: "var(--color-fainter)" },
  done: { fill: "var(--color-pass-soft)", stroke: "var(--color-pass)" },
  cancelled: { fill: "var(--color-active)", stroke: "var(--color-fainter)" },
};

const STATE_ICON: Record<NowState, ReactNode> = {
  running: <CirclePlay size={13} aria-hidden="true" />,
  review: <Eye size={13} aria-hidden="true" />,
  ready: <Circle size={13} aria-hidden="true" />,
  blocked: <Lock size={13} aria-hidden="true" />,
  backlog: <Circle size={13} aria-hidden="true" />,
  done: <CircleCheck size={13} aria-hidden="true" />,
  cancelled: <Circle size={13} aria-hidden="true" />,
};

function StatePill({ state }: { state: NowState }) {
  return (
    <span data-now-state={state} className={cn("inline-flex w-[84px] flex-none items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium leading-none", STATE_PILL[state])}>
      {STATE_ICON[state]}
      {STATE_LABEL[state]}
    </span>
  );
}

function TaskLink({ projectId, id, className }: { projectId: string; id: string; className?: string }) {
  return (
    <Link to="/p/$projectId/tasks/$taskId" params={{ projectId, taskId: id }} className={cn("font-mono text-[11.5px] text-info hover:underline", className)}>
      {id}
    </Link>
  );
}

function IdList({ projectId, ids, limit = 3 }: { projectId: string; ids: string[]; limit?: number }) {
  const shown = ids.slice(0, limit);
  return (
    <>
      {shown.map((id, i) => (
        <span key={id}>
          {i > 0 && " "}
          <TaskLink projectId={projectId} id={id} />
        </span>
      ))}
      {ids.length > limit && <span className="text-faint"> +{ids.length - limit}</span>}
    </>
  );
}

function ProgressBar({ unit }: { unit: NowUnit }) {
  const pct = (n: number) => (unit.total > 0 ? (n / unit.total) * 100 : 0);
  return (
    <div className="flex items-center gap-3">
      <div
        role="progressbar"
        aria-label={`${unit.done} of ${unit.total} done`}
        aria-valuemin={0}
        aria-valuemax={unit.total}
        aria-valuenow={unit.done}
        className="flex h-2 min-w-0 flex-1 overflow-hidden rounded-full bg-active"
      >
        <div className="h-full bg-pass" style={{ width: `${pct(unit.done)}%` }} />
        <div className="h-full bg-warn" style={{ width: `${pct(unit.review)}%` }} title={`${unit.review} in review`} />
        {unit.running > 0 && <div className="h-full bg-info" style={{ width: `${Math.max(pct(unit.running), 1.5)}%` }} />}
      </div>
      <div className="flex-none whitespace-nowrap font-mono text-[12px] text-ink">
        <span className="font-semibold">{unit.done}</span>
        <span className="text-faint"> / {unit.total}</span>
        {unit.review > 0 && <span className="ml-2 text-warn">+{unit.review} review</span>}
        {unit.dormant > 0 && <span data-now-unit-dormant className="ml-2 text-[11.5px] text-faint">· {unit.dormant} dormant</span>}
        {unit.archived > 0 && <span data-now-unit-archived className="ml-2 text-[11.5px] text-faint">{unit.archived} archived</span>}
      </div>
    </div>
  );
}

function RunningLine({ projectId, unit }: { projectId: string; unit: NowUnit }) {
  const row = useTaskRow();
  if (unit.runningTasks.length > 0) {
    return (
      <div className="space-y-1">
        {unit.runningTasks.map((task) => (
          <div key={task.id} data-now-running={task.id} {...row(task.id)} className={cn("flex min-w-0 items-baseline gap-2 rounded-md border border-info/40 bg-info-soft px-2.5 py-1.5 text-[12.5px]", TASK_ROW_CLASS)}>
            <CirclePlay size={13} className="relative top-[2px] flex-none text-info" aria-hidden="true" />
            <TaskIdText id={task.id} />
            <span className="min-w-0 flex-1 truncate text-ink" title={task.title}>{task.title}</span>
            <span className="flex-none whitespace-nowrap text-[11.5px] text-muted" title={task.since}>
              {evidenceText(task)}
            </span>
          </div>
        ))}
      </div>
    );
  }
  const stale = unit.staleClaims?.[0];
  return (
    <div className="flex min-w-0 items-baseline gap-2 text-[12.5px] text-muted">
      <Circle size={13} className="relative top-[2px] flex-none text-faint" aria-hidden="true" />
      <span className="flex-none">Nothing in flight</span>
      <span className="min-w-0 flex-1 truncate text-[11.5px] text-faint">
        {stale ? (
          <>stale claim <TaskLink projectId={projectId} id={stale.id} /> by {stale.actor || "unknown"}, {age(stale.since)}</>
        ) : unit.touched ? (
          <>last edit <TaskLink projectId={projectId} id={unit.touched.id} /> by {unit.touched.updatedBy || "unknown"}, {ago(unit.touched.updatedAt)}</>
        ) : null}
      </span>
    </div>
  );
}

function LastNext({ projectId, unit, stacked = false }: { projectId: string; unit: NowUnit; stacked?: boolean }) {
  return (
    <div className={cn("grid gap-x-4 gap-y-1 text-[12px] text-muted", !stacked && "sm:grid-cols-2")}>
      <div className="flex min-w-0 items-baseline gap-1.5" data-now-last>
        <span className="flex-none text-faint">Last done</span>
        {unit.lastDone ? (
          <>
            <TaskLink projectId={projectId} id={unit.lastDone.id} />
            <span className="min-w-0 flex-1 truncate" title={unit.lastDone.title}>{unit.lastDone.title}</span>
            <span className="flex-none text-faint">{ago(unit.lastDone.closedAt)}</span>
          </>
        ) : (
          <span className="text-faint">nothing yet</span>
        )}
      </div>
      <div className="flex min-w-0 items-baseline gap-1.5" data-now-next>
        <span className="flex-none text-faint">Next up</span>
        {unit.next ? (
          <>
            <TaskLink projectId={projectId} id={unit.next.id} />
            <span className="min-w-0 flex-1 truncate" title={unit.next.title}>{unit.next.title}</span>
          </>
        ) : (
          <span className="text-faint">nothing pickable</span>
        )}
      </div>
    </div>
  );
}

function NeedsLine({ projectId, needs }: { projectId: string; needs: NowNeeds }) {
  const parts: ReactNode[] = [];
  if (needs.gates.length > 0) {
    parts.push(
      <span key="gates">
        {needs.gates.length} open gate{needs.gates.length === 1 ? "" : "s"} on <IdList projectId={projectId} ids={needs.gates.map((g) => g.task)} limit={2} />
      </span>,
    );
  }
  if (needs.review.length > 0) {
    parts.push(
      <span key="review">
        {needs.review.length} in review (<IdList projectId={projectId} ids={needs.review} />)
      </span>,
    );
  }
  if (needs.blocked > 0) parts.push(<span key="blocked">{needs.blocked} blocked</span>);
  if (parts.length === 0) return <div className="text-[12px] text-faint">Needs you: nothing</div>;
  return (
    <div data-now-needs className="text-[12px] text-ink-soft">
      <span className="font-semibold text-ink">Needs you</span>{" "}
      {parts.flatMap((part, i) => (i === 0 ? [part] : [<span key={`sep${i}`} className="text-faint"> · </span>, part]))}
    </div>
  );
}

function UnitCard({ projectId, unit }: { projectId: string; unit: NowUnit }) {
  const navigate = useNavigate();
  const open = () => void navigate({ to: "/p/$projectId/now/$unitId", params: { projectId, unitId: unit.id } });
  return (
    <article
      data-now-card={unit.id}
      onClick={(event) => {
        if (!(event.target as HTMLElement).closest("a,button")) open();
      }}
      className={cn(
        "flex cursor-pointer flex-col gap-2.5 rounded-lg border bg-raised px-4 py-3 transition-colors hover:border-ink/40",
        unit.running > 0 ? "border-info/50" : "border-line",
      )}
    >
      <header className="flex min-w-0 items-baseline gap-2">
        <Link to="/p/$projectId/now/$unitId" params={{ projectId, unitId: unit.id }} className="flex-none font-mono text-[13px] font-semibold text-ink hover:underline">
          {unit.id}
        </Link>
        <h2 className="min-w-0 flex-1 truncate text-[13.5px] font-semibold text-ink" title={unit.title}>{unit.title}</h2>
        <span className="flex-none rounded border border-line px-1.5 py-px font-mono text-[10px] uppercase tracking-wide text-faint">{unit.kind}</span>
      </header>
      <ProgressBar unit={unit} />
      <RunningLine projectId={projectId} unit={unit} />
      {(unit.landed?.length ?? 0) > 0 && (
        <div data-now-unit-landed className="flex min-w-0 items-baseline gap-1.5 text-[12px] text-muted">
          <span className="flex-none text-faint">Landed today</span>
          <span className="min-w-0 flex-1 truncate">
            <IdList projectId={projectId} ids={(unit.landed ?? []).map((row) => row.id)} limit={4} />
          </span>
        </div>
      )}
      <LastNext projectId={projectId} unit={unit} stacked />
      <NeedsLine projectId={projectId} needs={unit.needs} />
    </article>
  );
}

/** A folded list of units behind one link: inactive and dormant share the card style. */
function UnitFold({ projectId, units, testAttr, children }: { projectId: string; units: NowUnit[]; testAttr: "data-now-inactive" | "data-now-dormant"; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  if (units.length === 0) return null;
  return (
    <section className="mt-6">
      <FoldToggle open={open} onToggle={() => setOpen(!open)} {...{ [testAttr]: "" }}>
        {children}
      </FoldToggle>
      {open && (
        <ul className="mt-2 divide-y divide-line-soft rounded-lg border border-line bg-raised">
          {units.map((unit) => (
            <li key={`${unit.kind}-${unit.id}`}>
              <Link to="/p/$projectId/now/$unitId" params={{ projectId, unitId: unit.id }} className="flex items-baseline gap-3 px-3 py-1.5 text-[12.5px] hover:bg-hover">
                <span className="w-16 flex-none font-mono text-[12px] text-ink">{unit.id}</span>
                <span className="min-w-0 flex-1 truncate text-muted">{unit.title}</span>
                <span className="flex-none font-mono text-[11.5px] text-faint">{unit.done}/{unit.total}</span>
                <span className="w-16 flex-none text-right text-[11.5px] text-faint">{unit.lastActivity ? ago(unit.lastActivity) : "no activity"}</span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

const plural = (n: number, word: string) => `${n} ${word}${n === 1 ? "" : "s"}`;

function InactiveList({ projectId, units }: { projectId: string; units: NowUnit[] }) {
  return (
    <UnitFold projectId={projectId} units={units} testAttr="data-now-inactive">
      {units.length} inactive
      <span className="text-faint">(landed, idle for 3+ days, or backlog only)</span>
    </UnitFold>
  );
}

function DormantList({ projectId, units, days, tasks }: { projectId: string; units: NowUnit[]; days: number; tasks: number }) {
  return (
    <UnitFold projectId={projectId} units={units} testAttr="data-now-dormant">
      {plural(units.length, "dormant unit")} · {plural(tasks, "dormant task")}
      <span className="text-faint">(untouched for {days > 0 ? days : 14}+ days)</span>
    </UnitFold>
  );
}

/**
 * Work › Now, the default Work view: what is in flight (with the evidence that
 * says so), what needs you, what landed today, then the active epics and waves.
 */
type NowTab = "inflight" | "needs" | "landed" | "units";

export function Now() {
  const { projectId } = useParams({ strict: false }) as { projectId: string };
  const search = useSearch({ strict: false }) as { tab?: NowTab };
  const tab: NowTab = search.tab ?? "inflight";
  const nowQ = useNow(projectId);
  useTick();
  const view = nowQ.data;
  const inFlight = view?.inFlight ?? [];
  const needs = view?.needsYou ?? [];
  const landed = view?.landed ?? [];
  const liveNeeds = view?.needsYouLive ?? groupNeeds(needs).filter((group) => !group.dormant).length;
  return (
    <Shell
      left={<WorkTitle projectId={projectId} current="now" />}
      right={view ? (
        <p data-now-summary className="truncate text-[12.5px] text-muted">
          {inFlight.length} in flight · {landed.length} landed today · {liveNeeds} need you
        </p>
      ) : undefined}
    >
      <div className="tk-scroll min-h-0 flex-1 overflow-y-auto bg-surface">
        <div className="mx-auto w-full max-w-[1280px] px-5 pb-16 pt-3 sm:px-8">
          {nowQ.isError ? (
            <ProductUnavailable>The Now view could not be read. Nothing here is guessed from partial data.</ProductUnavailable>
          ) : !view ? (
            <ProductLoading rows={3} />
          ) : (
            <>
              <UrlTabs<NowTab>
                label="Now"
                current={tab}
                tabs={[
                  { key: "inflight", label: "In flight", count: inFlight.length },
                  { key: "needs", label: "Needs you", count: liveNeeds },
                  { key: "landed", label: "Landed today", count: landed.length },
                  { key: "units", label: "Epics & waves" },
                ]}
              />
              <div role="tabpanel" data-now-tab={tab}>
                {tab === "inflight" && <InFlightList projectId={projectId} tasks={inFlight} activeHours={view.activeHours} />}
                {tab === "needs" && <NeedsYouList needs={needs} dormantDays={view.dormantDays} />}
                {tab === "landed" && <LandedList projectId={projectId} rows={landed} empty="Nothing closed or merged to the default branch in the last 24 hours." />}
                {tab === "units" && (
                  <>
                    <section aria-label="Epics and waves" className="mb-2">
                      <SectionHeading title="Epics and waves" count={view.units.length} detail="with work in flight, landed today, or ready and recently touched" />
                      {view.units.length === 0 ? (
                        <ProductEmpty title="No epic or wave is moving" detail="No epic or wave has work in flight, ready with recent activity, or landed in the last day." />
                      ) : (
                        <div className="grid gap-3 xl:grid-cols-2">
                          {view.units.map((unit) => (
                            <UnitCard key={`${unit.kind}-${unit.id}`} projectId={projectId} unit={unit} />
                          ))}
                        </div>
                      )}
                    </section>
                    <InactiveList projectId={projectId} units={view.inactive} />
                    <DormantList projectId={projectId} units={view.dormant ?? []} days={view.dormantDays} tasks={view.dormantTasks} />
                  </>
                )}
              </div>
            </>
          )}
        </div>
      </div>
      <TaskSlideOver context={nowTaskContext(view)} />
    </Shell>
  );
}

// ---- epic / wave page --------------------------------------------------

function WaitsOn({ projectId, ids }: { projectId: string; ids: string[] }) {
  return (
    <span className="text-[12px] text-muted">
      waits on{" "}
      {ids.map((id, i) => (
        <span key={id}>
          {i > 0 && ", "}
          <TaskLink projectId={projectId} id={id} />
        </span>
      ))}
    </span>
  );
}

function TaskRow({ projectId, task }: { projectId: string; task: NowTask }) {
  const running = task.state === "running";
  const row = useTaskRow();
  return (
    <li
      data-now-row={task.id}
      data-now-row-state={task.state}
      {...row(task.id)}
      className={cn(
        "grid grid-cols-[84px_92px_minmax(0,1fr)_auto] items-baseline gap-x-3 border-b border-line-soft px-3 py-1.5 text-[12.5px]",
        TASK_ROW_CLASS,
        running && "border-l-2 border-l-info bg-info-soft",
      )}
    >
      <StatePill state={task.state} />
      <TaskIdText id={task.id} />
      <span className={cn("min-w-0 truncate", task.state === "cancelled" ? "text-faint line-through" : "text-ink")} title={task.title}>{task.title}</span>
      <span className="min-w-0 max-w-[420px] truncate text-right">
        {running ? (
          <span className="text-[12px] text-muted">{evidenceText(task)}</span>
        ) : task.state === "blocked" && (task.waitsOn?.length ?? 0) > 0 ? (
          <WaitsOn projectId={projectId} ids={task.waitsOn ?? []} />
        ) : (task.gates?.length ?? 0) > 0 ? (
          <span className="text-[12px] text-warn">gate {task.gates?.join(", ")}</span>
        ) : task.state === "done" || task.state === "cancelled" ? (
          <span className="text-[11.5px] text-faint">{ago(task.closedAt)}</span>
        ) : task.parkReason ? (
          <ParkedReason reason={task.parkReason} />
        ) : null}
      </span>
    </li>
  );
}

function DependencyGraph({ projectId, tasks }: { projectId: string; tasks: NowTask[] }) {
  const navigate = useNavigate();
  const layout = layoutGraph(tasks);
  const short = shortIds(tasks.map((task) => task.id));
  const go = (id: string) => void navigate({ to: "/p/$projectId/tasks/$taskId", params: { projectId, taskId: id } });
  return (
    <section aria-label="Dependency graph" data-now-graph className="mb-4 rounded-lg border border-line bg-raised px-3 py-2.5">
      <div className="mb-1.5 flex items-center gap-3 text-[11.5px] text-faint">
        <span className="font-semibold text-muted">Dependencies</span>
        <span>left to right: a task waits on the tasks to its left</span>
        <span className="ml-auto flex flex-wrap gap-x-3">
          {(["running", "review", "ready", "blocked", "backlog"] as NowState[]).map((state) => (
            <span key={state} className="inline-flex items-center gap-1">
              <span className="inline-block h-2.5 w-2.5 rounded-sm border" style={{ background: STATE_VAR[state].fill, borderColor: STATE_VAR[state].stroke }} />
              {STATE_LABEL[state]}
            </span>
          ))}
        </span>
      </div>
      {layout.nodes.length > 0 && (
        <div className="overflow-x-auto">
          <svg width={layout.width} height={layout.height} role="img" aria-label="Task dependency graph" className="block">
            <defs>
              <marker id="now-arrow" viewBox="0 0 6 6" refX="5" refY="3" markerWidth="6" markerHeight="6" orient="auto">
                <path d="M0,0 L6,3 L0,6 z" fill="var(--color-faint)" />
              </marker>
            </defs>
            {layout.edges.map((edge) => (
              <path key={`${edge.from}>${edge.to}`} d={edge.path} fill="none" stroke="var(--color-fainter)" strokeWidth="1.2" markerEnd="url(#now-arrow)" />
            ))}
            {layout.nodes.map(({ task, x, y }) => {
              const colour = STATE_VAR[task.state];
              return (
                <g key={task.id} transform={`translate(${x},${y})`} className="cursor-pointer" onClick={() => go(task.id)} data-now-node={task.id} data-now-node-state={task.state}>
                  <title>{`${task.id}: ${task.title} (${STATE_LABEL[task.state]})`}</title>
                  <rect width={NODE_W} height={NODE_H} rx="4" fill={colour.fill} stroke={colour.stroke} strokeWidth={task.state === "running" ? 2 : 1} />
                  <text x={NODE_W / 2} y={NODE_H / 2 + 3.5} textAnchor="middle" fontSize="10.5" fontFamily="var(--font-mono)" fill={task.state === "running" ? "var(--color-surface)" : "var(--color-ink)"}>
                    {short(task.id)}
                  </text>
                </g>
              );
            })}
          </svg>
        </div>
      )}
      {layout.loose.length > 0 && (
        <div className={cn("flex flex-wrap items-center gap-1.5", layout.nodes.length > 0 && "mt-2 border-t border-line-soft pt-2")}>
          <span className="mr-1 text-[11.5px] text-faint">{layout.loose.length} with no open dependencies either way</span>
          {layout.loose.map((task) => {
            const colour = STATE_VAR[task.state];
            return (
              <button
                key={task.id}
                type="button"
                onClick={() => go(task.id)}
                title={`${task.id}: ${task.title} (${STATE_LABEL[task.state]})`}
                data-now-loose={task.id}
                data-now-node-state={task.state}
                className="rounded border px-1.5 py-0.5 font-mono text-[10.5px]"
                style={{ background: colour.fill, borderColor: colour.stroke, color: task.state === "running" ? "var(--color-surface)" : "var(--color-ink)" }}
              >
                {short(task.id)}
              </button>
            );
          })}
        </div>
      )}
    </section>
  );
}

export function NowUnitPage() {
  const { projectId, unitId } = useParams({ strict: false }) as { projectId: string; unitId: string };
  const unitQ = useNowUnit(projectId, unitId);
  const [showClosed, setShowClosed] = useState(false);
  const [showDormant, setShowDormant] = useState(false);
  useTick();
  const unit: NowUnitDetail | undefined = unitQ.data;
  const dormantCount = unit?.tasks.filter((task) => isOpen(task) && task.dormant).length ?? 0;
  const tasks = unit ? (showDormant ? unit.tasks : unit.tasks.filter((task) => !task.dormant || !isOpen(task))) : [];
  const open = tasks.filter(isOpen);
  const closed = tasks.filter((task) => !isOpen(task));
  const done = closed.filter((task) => task.state === "done").length;
  const cancelled = closed.length - done;
  return (
    <div className="tk-scroll h-full overflow-y-auto bg-surface">
      <div className="mx-auto w-full max-w-[1100px] px-5 pb-16 pt-5 sm:px-8">
        <Link to="/p/$projectId/now" params={{ projectId }} className="mb-3 inline-flex items-center gap-1 text-[12px] text-muted hover:text-ink">
          <ArrowLeft size={13} aria-hidden="true" /> Now
        </Link>
        {unitQ.isError ? (
          <ProductUnavailable>No epic or wave named {unitId} could be read.</ProductUnavailable>
        ) : !unit ? (
          <ProductLoading rows={3} />
        ) : (
          <>
            <header className="mb-4 space-y-2.5">
              <div className="flex min-w-0 items-baseline gap-3">
                <h1 className="min-w-0 truncate text-[20px] font-semibold tracking-[-0.02em] text-ink" title={unit.title}>
                  <span className="mr-2 font-mono text-[16px]">{unit.id}</span>
                  {unit.title}
                </h1>
                <span className="flex-none rounded border border-line px-1.5 py-px font-mono text-[10px] uppercase tracking-wide text-faint">{unit.kind}</span>
              </div>
              <ProgressBar unit={unit} />
              <RunningLine projectId={projectId} unit={unit} />
              <LastNext projectId={projectId} unit={unit} />
              <NeedsLine projectId={projectId} needs={unit.needs} />
            </header>
            {open.length > GRAPH_MAX_OPEN ? (
              <p className="mb-3 text-[11.5px] text-faint">{open.length} open tasks: too many for a readable graph, so only the list is shown.</p>
            ) : graphReadable(tasks) ? (
              <DependencyGraph projectId={projectId} tasks={tasks} />
            ) : null}
            {open.length === 0 ? (
              <ProductEmpty title="Nothing open" detail={dormantCount > 0 ? `Nothing active here; ${dormantCount} dormant ${dormantCount === 1 ? "task is" : "tasks are"} hidden.` : "Every task here is done or cancelled."} />
            ) : (
              <ul data-now-list className="overflow-hidden rounded-lg border border-line bg-raised">
                {open.map((task) => (
                  <TaskRow key={task.id} projectId={projectId} task={task} />
                ))}
              </ul>
            )}
            {dormantCount > 0 && (
              <section className="mt-3">
                <FoldToggle open={showDormant} onToggle={() => setShowDormant(!showDormant)} data-now-dormant-toggle="">{dormantCount} dormant</FoldToggle>
              </section>
            )}
            {closed.length > 0 && (
              <section className="mt-3">
                <button type="button" onClick={() => setShowClosed(!showClosed)} aria-expanded={showClosed} data-now-done-toggle className="flex items-center gap-1.5 text-[12.5px] text-muted hover:text-ink">
                  {showClosed ? <ChevronDown size={14} aria-hidden="true" /> : <ChevronRight size={14} aria-hidden="true" />}
                  {done} done{cancelled > 0 ? `, ${cancelled} cancelled` : ""}
                </button>
                {showClosed && (
                  <ul className="mt-2 overflow-hidden rounded-lg border border-line bg-raised">
                    {closed.map((task) => (
                      <TaskRow key={task.id} projectId={projectId} task={task} />
                    ))}
                  </ul>
                )}
              </section>
            )}
            {unit.archived > 0 && <ArchivedSection projectId={projectId} epicId={unit.id} count={unit.archived} className="mt-3" />}
          </>
        )}
      </div>
      <TaskSlideOver context={(id) => {
        const task = unit?.tasks.find((item) => item.id === id && item.state === "running");
        return task ? <div data-context="in-flight"><span className="font-medium text-ink">In flight:</span> {evidenceText(task)}</div> : null;
      }} />
    </div>
  );
}
