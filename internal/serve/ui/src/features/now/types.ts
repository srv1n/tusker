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
  source?: "run" | "status" | "claim";
  stale?: boolean;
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
}
