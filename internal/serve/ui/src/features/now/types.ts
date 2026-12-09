/** Mirrors cmd/tusker/now_view.go. */

export type NowState = "running" | "review" | "ready" | "blocked" | "backlog" | "done" | "cancelled";

export interface NowTask {
  id: string;
  title: string;
  state: NowState;
  priority?: string;
  wave?: string;
  waitsOn?: string[];
  dependsOn?: string[];
  gates?: string[];
  actor?: string;
  since?: string;
  /** What puts it in flight: a run lease, in_progress, a claim, or evidence (commit, worktree, edit). */
  source?: "run" | "status" | "claim" | "commit" | "worktree" | "edit";
  /** The branch, worktree or editor behind `source`. */
  detail?: string;
  /** Why it is in flight, worded at read time, e.g. "commit 24m ago on dpr-0014c". */
  reason?: string;
  stale?: boolean;
  epic?: string;
  updatedAt?: string;
  updatedBy?: string;
  closedAt?: string;
  closedBy?: string;
  /** Column in the open-task graph; -1 for closed tasks. */
  layer: number;
  /** Open, untouched for the dormant window; views hide it behind one "N dormant" toggle. */
  dormant?: boolean;
  /** Why a parked task waits. */
  parkReason?: string;
}

export interface NowNeeds {
  gates: { task: string; gate?: string }[];
  review: string[];
  input: string[];
  blocked: number;
}

export interface NowUnit {
  id: string;
  kind: "epic" | "wave";
  title: string;
  status: string;
  total: number;
  done: number;
  review: number;
  running: number;
  ready: number;
  blocked: number;
  backlog: number;
  cancelled: number;
  doneRecently: number;
  runningTasks: NowTask[];
  staleClaims?: NowTask[];
  lastDone: NowTask | null;
  touched: NowTask | null;
  next: NowTask | null;
  needs: NowNeeds;
  lastActivity?: string;
  lastTouched?: string;
  active: boolean;
  /** Dormant open member tasks; still counted in `total`. */
  dormant: number;
  /** Archived tasks of an epic; archived done ones are already in `done` and `total`. */
  archived: number;
  /** The unit's work that landed in the last day. */
  landed?: NowLanded[];
}

/** A task that landed in the last day: closed, or merged / committed on the default branch. */
export interface NowLanded {
  id: string;
  title: string;
  epic?: string;
  how: "closed" | "merged" | "commit";
  detail?: string;
  at: string;
  /** Part of the work landed; the task is still open. */
  open?: boolean;
  reason: string;
}

/** Something waiting on a person, with one plain line saying what to do. */
export interface NowNeed {
  id: string;
  kind: "gate" | "question" | "permission" | "rework" | "failed" | "review" | "escalation";
  taskId?: string;
  title: string;
  epic?: string;
  gateId?: string;
  need: string;
  since?: string;
  /** Inbox tab: action (gate, question, permission, rework, failed), review, escalation. */
  category?: "action" | "review" | "escalation";
  /** A review or escalation untouched for the dormant window: listed, not counted. */
  dormant?: boolean;
}

export interface NowUnitDetail extends NowUnit {
  tasks: NowTask[];
}

export interface NowView {
  project: string;
  at: string;
  units: NowUnit[];
  inactive: NowUnit[];
  /** Dormant epics/waves, removed from `inactive`. */
  dormant: NowUnit[];
  dormantDays: number;
  dormantTasks: number;
  /** Every task being worked on, newest evidence first. */
  inFlight?: NowTask[];
  landed?: NowLanded[];
  needsYou?: NowNeed[];
  /** Live needs, one per task and category: the sidebar badge. */
  needsYouLive?: number;
  /** The in-flight window in hours (lifecycle.active_hours). */
  activeHours?: number;
}
