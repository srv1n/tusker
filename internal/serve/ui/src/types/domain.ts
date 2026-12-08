/*
  Tusker Serve — domain model.

  These types mirror the tusker runtime store & vault as the serve JSON API is
  expected to expose it. The backend is still being built; where a shape is a
  best-guess ahead of the API, it is marked `// TODO(api)` and tracked in
  Screens render against these types through the API client
  and the real API later — the shapes should not change when we swap.
*/

// ----------------------------------------------------------------------------
// Shared enums / unions
// ----------------------------------------------------------------------------

export type Runner = "codex" | "claude";
export type Lane = "execute" | "review";

/** Task lifecycle, mirrors tusker task status. */
export type TaskStatus =
  "backlog" | "ready" | "in_progress" | "review" | "blocked" | "done";

/**
 * The one displayed task state (docs/system/proposals/task-states.md). Computed
 * by the server; the UI only renders it and never derives a task or wave label
 * from status, readiness, lease, attempt outcome, or operator state.
 */
export type TaskStateCode =
  "backlog" | "planned" | "working" | "needs_input" | "blocked" | "in_review" | "done" | "canceled";

export interface TaskState {
  state: TaskStateCode;
  label: string;
  category: "not_started" | "active" | "closed";
  next_actor: "architect" | "daemon" | "worker" | "you" | "reviewer" | "nobody";
  reason_code: string;
  /** One line for a person; for a worker question this is the question itself. */
  reason: string;
  next_action: string;
}

export type Readiness =
  "ready" | "blocked_dependency" | "blocked_gate" | "draft";
export type Priority = "p0" | "p1" | "p2" | "p3";
export type Risk = "low" | "medium" | "high" | "critical";

/** Per-acceptance-row proof state. */
/** "stale": passed, but the work changed since; accepting reruns the check. */
export type ProofStatus = "pending" | "pass" | "fail" | "stale";

/** The five human-gate kinds the needs-me queue routes (packet §4.1). */
export type GateKind =
  "clarify" | "provision" | "approve-spec" | "review" | "failed";

/** Run liveness derived from time-since-last-event (packet §4.2). */
export type Liveness = "fresh" | "stale" | "dead";

/** Actions exposed by a run's canonical recovery/control projection. */
export type RunAction =
  | "reconnect"
  | "continue"
  | "recover_context"
  | "pause"
  | "stop"
  | "start_fresh";

export interface RunActionCapability {
  action: RunAction | string;
  available: boolean;
  reason?: string;
  provider?: string;
  target?: string;
  acknowledged?: boolean;
}

export interface RunActionReadback {
  action: RunAction | string;
  state: "pending" | "accepted" | "refused" | "settled" | "unknown" | string;
  requestId?: string;
  generation?: number;
  reason?: string;
}

/** Capture and freshness facts stay separate from lease liveness. */
export interface RunActivityFreshness {
  captureState?: "available" | "partial" | "missing" | "unavailable" | string;
  captureReason?: string;
  heartbeatAt?: string | null;
  messageAt?: string | null;
  toolAt?: string | null;
  heartbeatAgeSec?: number | null;
  messageAgeSec?: number | null;
  toolAgeSec?: number | null;
}

export interface RunCheckpoint {
  completedAction?: string;
  unresolvedAction?: string;
  operation?: string;
  state?: string;
  reason?: string;
}

export interface RunControlProjection {
  capabilities?: RunActionCapability[];
  pending?: RunActionReadback;
  readback?: RunActionReadback;
  checkpoint?: RunCheckpoint;
}

export interface RunSayResponse {
  ok: boolean;
  refused?: boolean;
  reason?: string;
  duplicate?: boolean;
  delivery?: { id: string; body: string; state: string; storedAt: string };
}

/**
 * The run outcomes we style with a known hue/label. The trailing `(string & {})`
 * makes this an OPEN enum: the API may add outcomes (e.g. a review-complete /
 * awaiting-land state) that must still render — as a humanized label with a
 * neutral tone — rather than break a closed switch. Keep every consumer routing
 * through the tone helpers (`outcomeLabelOf` / `outcomeToneOf`) so a new value
 * never renders blank or throws.
 */
export type KnownRunOutcome =
  | "idle"
  | "running"
  | "stale"
  | "succeeded"
  | "failed"
  | "outcome-unknown"
  | "interrupted"
  | "released"
  | "terminal"
  | "retry-queued"
  | "parked-no-progress"
  | "parked-budget";

export type RunOutcome = KnownRunOutcome | (string & {});

/** Lease state, likewise an open enum so new daemon lease states still display. */
export type LeaseState =
  "held" | "released" | "expired" | "unclaimed" | (string & {});

/** Result of POST /api/runs/:taskId/redrive — a redrive must never be silent. */
export interface RedriveResult {
  ok: boolean;
  refused?: boolean;
  requeued?: boolean;
  reason: string;
  taskId?: string;
  canonicalStatus?: string;
  leaseState?: string;
}

export interface RecoveryResult {
  ok: boolean;
  refused?: boolean;
  admitted?: boolean;
  action: "retry_review" | "recover_unknown" | "rerun_checks" | "adopt_completed";
  taskId: string;
  lane?: Lane | "verify";
  reason: string;
}

export interface RunActionResult {
  ok: boolean;
  refused?: boolean;
  state?: string;
  pending?: boolean;
  settled?: boolean;
  unknown?: boolean;
  supported?: boolean;
  action: RunAction | string;
  taskId: string;
  reason: string;
  readback?: RunActionReadback;
}

/** Result of POST /api/runs/:taskId/interrupt with canonical store readback. */
export interface InterruptResult {
  ok: boolean;
  refused?: boolean;
  interrupted: boolean;
  reason: string;
  taskId: string;
  leaseState?: LeaseState;
  leaseStateRaw?: string;
  processRunning: boolean;
}

export interface ActionIssue {
  code: string;
  message: string;
  path?: string | null;
  hint?: string | null;
  context?: unknown;
}

export interface ActionResult {
  ok: boolean;
  refused?: boolean;
  reason: string;
  command?: string;
  output?: string;
  issue?: ActionIssue;
  taskId?: string;
  gateId?: string;
  evidenceId?: string;
  feedbackPath?: string;
  canonicalStatus?: string;
  projectId?: string;
  automationEnabled?: boolean;
  automationSource?: string;
  discard?: DiscardImpact;
  automation?: ProjectAutomationReport;
}

/**
 * Shared self-service recovery diagnosis rendered by wave list/detail and
 * task surfaces. Cause codes reuse the CLI doctor finding codes so the UI
 * and `tusker doctor` agree on the same cause, code, and scoped IDs. A
 * queued directive is reported as queued, never as running.
 */
export interface RecoveryDiagnosis {
  authorization: string;
  queued: boolean;
  blockingCause?: string;
  causeCode?: string;
  nextActor?: string;
  nextAction?: string;
  schedule?: {
    project_id: string;
    tier: string;
    cadence_ms: number;
    last_activity_at?: string;
    last_activity_reason?: string;
    last_poll_at?: string;
    next_due_at?: string;
    recorded_at: string;
  };
  overdue?: boolean;
  escalations?: Array<{
    fingerprint: string;
    kind: string;
    project_id: string;
    record_id: string;
    evidence: string;
    recorded_at: string;
  }>;
  capabilities: {
    safeRepair: boolean;
    safeRepairReason?: string;
  };
}

export interface AutomationScopeWave {
  wave_id: string;
  title?: string;
  members: string[];
  frontier: string[];
  eligible_count: number;
  total_count: number;
  project_id: string;
}

export interface AutomationScopeDirective {
  record_id: string;
  wave_id?: string;
  actor?: string;
  reason?: string;
}

export interface AutomationScope {
  project_id: string;
  waves: AutomationScopeWave[];
  directives: AutomationScopeDirective[];
  excluded: Array<{ wave_id: string; reason: string }>;
}

export interface AutomationAuditEvent {
  event_id: string;
  project_id: string;
  actor: string;
  source: string;
  before_enabled: boolean;
  after_enabled: boolean;
  created_at: string;
}

export interface ProjectAutomationReport {
  beforeEnabled: boolean;
  afterEnabled: boolean;
  actor: string;
  source: string;
  scope: AutomationScope;
  scopeUnavailable?: string;
  audit?: AutomationAuditEvent;
  auditTrail?: AutomationAuditEvent[];
}

export interface DirectStartBlocker { code: string; taskId?: string; gateId?: string; reason: string; action: string }
export interface DirectStartControl { action: "wave start" | "wave pause" | "wave resume" | "task start"; enabled: boolean; scope: string; reason?: string }
export interface ProofInvalidation { kind: "missing" | "failed" | "unavailable" | "changed"; dimension: string; previous?: string; current?: string; nextActor: string; recovery: "rerun_checks"; explanation: string }
export interface WaveReviewMemberRecovery { action: "retry_task" | "recover_unknown" | "rerun_checks" | "retry_review" | "adopt_completed"; enabled: boolean; reason?: string; attempts?: number; maxAttempts?: number }
export interface WaveReviewMember { taskId: string; title: string; /** The member's one displayed task state, attached by the server. */ state?: TaskState; phase?: "executing" | "awaiting_review" | "reviewing" | "proof_blocked" | "blocked" | "failed" | "outcome_unknown" | "completed" | "paused" | "capacity_wait" | "rework" | "queued"; lane?: Lane; responsible?: string; recovery?: WaveReviewMemberRecovery; completionReported?: boolean; waitingReason?: string; dependencies?: string[]; executeRoute?: string; reviewRoute?: string; acceptance?: string[]; verification?: string[]; instructions?: string; proofInvalidation?: ProofInvalidation }
export interface WaveReviewHumanAction { taskId: string; taskTitle: string; action: HumanAction }
export interface WaveExternalDependency {
  taskId: string;
  title?: string;
  status?: string;
  readiness?: string;
  /** The dependency's displayed state, when the server supplies it. */
  state?: TaskState;
  waveId?: string;
  waveTitle?: string;
  classification: "external" | "missing" | "unavailable";
}
export interface WaveReview { schema: "tusker.wave-review/v1"; waveId: string; title: string; outcome: string; state: "Planned" | "Running" | "Paused" | "Waiting" | "Completed" | "Cancelled"; authorization: "inert" | "authorized" | "paused" | "stale"; materialFingerprint: string; members: WaveReviewMember[]; externalDependencies: WaveExternalDependency[]; frontiers: string[][]; humanActions?: WaveReviewHumanAction[]; blockers: DirectStartBlocker[]; controls: DirectStartControl[] }
export interface DirectStartResult { schema: "tusker.direct-start/v1"; subject: string; scope: "task" | "wave"; state: string; authorization: string; materialFingerprint?: string; reason?: string; queuedTaskIds?: string[]; claimedTaskIds?: string[]; replayed: boolean; blockers?: DirectStartBlocker[]; controls?: DirectStartControl[] }

export interface DiscardDependent {
  id: string;
  title: string;
  status: string;
}

export interface DiscardImpact {
  taskId: string;
  title: string;
  status: string;
  directDependents: DiscardDependent[];
  cascadeDependents: DiscardDependent[];
  openGates: string[];
  requiresResolution: boolean;
  preservesHistory: boolean;
}

export type DocKind =
  "spec" | "decision" | "knowledge" | "task" | "epic" | "dashboard";

// ----------------------------------------------------------------------------
// Execution observability (read model; lifecycle dimensions never collapse)
// ----------------------------------------------------------------------------

export interface ExecutionCapability {
  action: string;
  available: boolean;
  target?: string;
  reason?: string;
  provider?: string;
  provider_owned: boolean;
}
export interface ProviderCapabilityFact {
  name: string;
  state: "true" | "false" | "unknown" | string;
  provenance: string;
  fresh_at: string;
}
export interface ExecutionLifecycle {
  lease_state: string;
  attempt_outcome: string;
  session_ref: string;
  provider_status: string;
  delivery_state: string;
  process_observed: boolean;
  admission_state: string;
  process_state: string;
  outcome_state: string;
  session_state: string;
  child_attention_state: string;
  derived_phase: string;
}
export interface ExecutionNode {
  execution_id: string;
  root_execution_id: string;
  parent_execution_id: string;
  project_id: string;
  node_kind: string;
  display_name: string;
  effective_display_name: string;
  task_id: string;
  wave_id: string;
  bound_task_id: string;
  bound_wave_id: string;
  binding_generation: number;
  binding_at: string;
  proof_eligible: boolean;
  attempt_id: string;
  source: string;
  provider: string;
  provider_session_id: string;
  effective_provider_session_id: string;
  provider_child_handle: string;
  agent_type: string;
  created_at: string;
  provider_status: string;
  provider_owned: boolean;
  provider_capabilities: ProviderCapabilityFact[];
  lifecycle: ExecutionLifecycle;
  active_children: number;
  failed_children: number;
  attention_children: number;
  partial_visibility: boolean;
  diagnostics: string[];
  controls: ExecutionCapability[];
}
export interface ExecutionEdge {
  parent_execution_id: string;
  child_execution_id: string;
  kind: string;
  created_at: string;
}
export interface ExecutionGraph {
  schema: "tusker.execution-graph/v1";
  nodes: ExecutionNode[];
  edges: ExecutionEdge[];
  next_cursor?: string;
  partial_visibility: boolean;
}
export interface ExecutionTimelineRow {
  source_execution_id: string;
  source_epoch: string;
  source_sequence: number;
  provider: string;
  provider_event_id: string;
  observation_id: string;
  occurred_at: string;
  status: string;
  authoritative: boolean;
  cursor?: string;
}
export interface ExecutionTimeline {
  schema: "tusker.execution-timeline/v1";
  rows: ExecutionTimelineRow[];
  next_cursor?: string;
  previous_cursor?: string;
  committed_tail?: string;
  reset?: boolean;
  gap?: boolean;
  stale_cursor?: boolean;
  older?: boolean;
  newer?: boolean;
}
/** GET /api/processes — mirrors serveProcess in cmd/tusker/serve_runs.go. */
export type ProcessState = "running" | "long_running" | "silent" | "stopping" | "stopped";
export interface TuskerProcess {
  id: number;
  kind: "agent_session" | "check";
  what: string;
  owner: string;
  projectId?: string;
  taskIds?: string[];
  attemptId?: string;
  state: ProcessState;
  reason?: string;
  rule?: string;
  pid: number;
  pgid: number;
  startedAt: string;
  lastSignOfLife: string;
  endedAt?: string;
  runtimeSec: number;
  quietSec: number;
  silenceLimitSec: number;
  canStop: boolean;
}
export interface ProcessList {
  processes: TuskerProcess[];
  generatedAt: string;
}
export interface ExecutionInbox {
  schema: "tusker.execution-graph/v1";
  executions: ExecutionNode[];
  read_only: boolean;
}
export interface ExecutionBindingPreview {
  ok: boolean;
  task_id?: string;
  wave_id?: string;
  binding_generation?: number;
  conflicts?: number;
  proof_boundary: string;
  error?: string;
}

// ----------------------------------------------------------------------------
// Projects & navigation
// ----------------------------------------------------------------------------

export interface ProjectSummary {
  id: string;
  logicalId?: string;
  name: string;
  repoRoot: string;
  vaultRoot: string;
  visible?: boolean;
  auxiliary?: boolean;
  /** Seeded by `tusker demo seed`; carries a "Demo" badge in navigation. */
  demo?: boolean;
  checkouts?: CheckoutSummary[];
  registryPreview?: {
    duplicatePathAliases: string[];
    relatedWorktreeGroups: string[][];
    missingRegistrations: string[];
    separateRepositoryIds: string[];
  };
  automationEnabled: boolean;
  automationSource?: string;
  workspaceMode?: string;
  workspaceSource?: string;
  maxActiveRunsPerProject?: number;
  concurrencySource?: string;
  health: string;
  lastError?: string | null;
  /** Items in this project waiting on the human. Drives the sidebar badge. */
  needsCount: number;
  /** Live agent activity: any active runs? drives the pulse dot. */
  activeRuns: number;
  /** Highest-severity liveness across this project's active runs. */
  worstLiveness: Liveness | null;
  daemonConnected: boolean;
  /** Adaptive safety reconciliation; CLI/UI activity resets a project to hot. */
  reconciliation?: {
    tier: "" | "live" | "hot" | "warm" | "cool" | "cold";
    cadenceMs: number;
    lastActivityAt?: string;
    lastActivityReason?: string;
    lastPollAt?: string;
    nextDueAt?: string;
  };
}

export interface CheckoutSummary {
  id: string;
  label: string;
  repoRoot: string;
  vaultRoot: string;
  automationEnabled: boolean;
  automationSource?: string;
  branch?: string;
  head?: string;
  git: boolean;
  detached: boolean;
  available: boolean;
  activity: string;
  activeRuns: number;
  health: string;
  error?: string;
}

export function projectContainsCheckout(
  project: ProjectSummary,
  checkoutId: string,
): boolean {
  return (
    project.id === checkoutId ||
    (project.checkouts ?? []).some((checkout) => checkout.id === checkoutId)
  );
}

export function projectVisibleInNavigation(project: ProjectSummary): boolean {
  return (
    project.visible !== false &&
    !project.auxiliary &&
    (!project.checkouts?.length ||
      project.checkouts.some((checkout) => checkout.available))
  );
}

export interface ProjectRegistrationResult extends ActionResult {
  projectId?: string;
}

// GET /api/config?key= — one config key's layered resolution. Keep the names
// aligned with configResolveReport / configResolveSourceValue in
// runner_profiles.go. `note` carries provenance caveats such as a value being
// ignored at the user-global layer.
export interface ConfigSourceValue {
  source: string;
  path?: string;
  present: boolean;
  winning: boolean;
  value?: unknown;
  note?: string;
}

export interface ConfigResolution {
  ok: boolean;
  key: string;
  value: unknown;
  source: string;
  path?: string;
  sources: ConfigSourceValue[];
}

// POST /api/setup/doctor|repair — mirror setupDoctorReport / setupFinding in
// setup_doctor.go. Findings with status "ok" describe healthy checks.
export interface SetupFinding {
  code: string;
  status: string;
  path?: string;
  message: string;
  action?: string;
  repairable: boolean;
  changed?: boolean;
}

export interface SetupDoctorReport {
  schema: string;
  repo_root: string;
  dry_run: boolean;
  ok: boolean;
  findings: SetupFinding[];
}

export interface SetupDoctorResult extends ActionResult {
  report?: SetupDoctorReport;
}

// One versioned, read-only operations contract is shared by CLI, Serve, and
// the desktop shell. Keep these names aligned with factory_operations.go.
export interface FactoryOperationsProjection {
  schema: "tusker.factory-operations/v1";
  readOnly: true;
  generatedAt: string;
  project: {
    id: string;
    name: string;
    registered: boolean;
    enabled: boolean;
    health: string;
    automationEnabled: boolean;
    automationProvenance: string;
    dispatchScope: FactoryOperationsMode;
    completionMode: FactoryOperationsMode;
    promotionMode: {
      configured: boolean;
      mode: string;
      provenance: string;
      observe: boolean;
      stage: boolean;
      promote: boolean;
      release: boolean;
    };
  };
  authority: {
    defaultRef: string;
    defaultSha?: string;
    waves: FactoryOperationsWaveAuthority[];
  };
  capacity: {
    global: FactoryOperationsCapacityLimit;
    project: FactoryOperationsCapacityLimit;
    resourceHolds: FactoryOperationsResourceHold[];
  };
  sectionOrder: [
    "delivered",
    "workingNow",
    "reviewOrRework",
    "blocked",
    "needsYourDecision",
    "nextFrontier",
  ];
  delivered: FactoryOperationsItem[];
  workingNow: FactoryOperationsItem[];
  reviewOrRework: FactoryOperationsItem[];
  blocked: FactoryOperationsItem[];
  needsYourDecision: FactoryOperationsDecision[];
  nextFrontier: FactoryOperationsItem[];
}

export interface FactoryOperationsMode {
  configured?: string;
  effective: string;
  provenance: string;
  warning?: string;
  repair?: string;
}

export interface FactoryOperationsWaveAuthority {
  waveId: string;
  title: string;
  state: string;
  fingerprintHealth: string;
  currentFingerprint?: string;
  authorizedFingerprint?: string;
  integrationRef: string;
  integrationSha?: string;
  safeAction: string;
  href: string;
}

export interface FactoryOperationsCapacityLimit {
  active: number;
  limit: number;
  available: number;
}

export interface FactoryOperationsResourceHold {
  name: string;
  purpose: string;
  projectId: string;
  taskId?: string;
}

export interface FactoryOperationsArtifact {
  taskId: string;
  taskHref: string;
  kind: string;
  priority: number;
  summary: string;
  acceptanceIds: string[];
  evidenceRef: string;
  artifactRef?: string;
  evidenceHref: string;
}

export interface FactoryOperationsItem {
  id: string;
  kind: string;
  taskId?: string;
  waveId?: string;
  title: string;
  state: string;
  productOutcome: string;
  cause?: string;
  affectedTaskIds: string[];
  automaticNextAction: string;
  safeAction: string;
  acceptedArtifacts: FactoryOperationsArtifact[];
  revisions: {
    stateRevision?: string;
    workRevision?: number;
    implementationSha?: string;
    resultRevision?: string;
    integrationRef?: string;
    integrationSha?: string;
    defaultRef?: string;
    defaultSha?: string;
  };
  href: string;
}

export interface FactoryOperationsDecision {
  gateId: string;
  owner: string;
  action: string;
  verification: string;
  whyHuman: string;
  affectedTaskIds: string[];
  automaticNextAction: string;
  safeAction: string;
  href: string;
}

// ----------------------------------------------------------------------------
// Needs-me queue
// ----------------------------------------------------------------------------

export interface NeedBase {
  id: string;
  kind: GateKind | "question" | "permission";
  projectId: string;
  projectName: string;
  taskId: string;
  taskTitle: string;
  /** Present when this need is backed by a first-class human gate. */
  gateId?: string;
  blockedTaskIds?: string[];
  /** How much downstream work this item blocks — primary ranking key. */
  blocking: number;
  priority: Priority;
  /** ISO timestamp the item entered the human's queue. */
  since: string;
  humanAction?: HumanAction;
  /** Present when the need belongs to a task. */
  state?: TaskState;
}

export interface ClarifyNeed extends NeedBase {
  kind: "clarify";
  question: string;
}
export interface ProvisionNeed extends NeedBase {
  kind: "provision";
  /** Concrete ask, e.g. "set S3/R2 keys". */
  ask: string;
  /** Where the credential/material is expected. */
  path?: string;
}
export interface ApproveSpecNeed extends NeedBase {
  kind: "approve-spec";
  specTitle: string;
  specPath: string;
}
export interface ReviewNeed extends NeedBase {
  kind: "review";
  acceptance: AcceptanceRow[];
}
export interface FailedNeed extends NeedBase {
  kind: "failed";
  lastError: string;
  attempts: number;
}
export interface QuestionNeed extends NeedBase {
  kind: "question";
  messageId: string;
  body: string;
  recipientLabel: string;
  yieldSender: boolean;
}
export interface PermissionNeed extends NeedBase {
  kind: "permission";
  requestId: string;
}

export type NeedItem =
  ClarifyNeed | ProvisionNeed | ApproveSpecNeed | ReviewNeed | FailedNeed | QuestionNeed | PermissionNeed;

// ----------------------------------------------------------------------------
// Runs
// ----------------------------------------------------------------------------

export interface RunSummary {
  operatorState?: {
    state: "queued" | "working" | "waiting_on_you" | "quiet" | "blocked" | "failed" | "lost" | "stopped" | "finished";
    since?: string;
    reason?: { code: string; class: string; guidance: string; retryable: boolean; source: string } | null;
    evidence?: { owner_alive?: boolean; last_activity_at?: string; last_heartbeat_at?: string; tool_in_flight?: boolean; open_question_id?: string };
    quiet_after_sec?: number;
  };
  sayRoute?: { mode: "soft" | "hard" | "none"; available: boolean; note: string; reason?: string };
  lastSayDelivery?: { id: string; body: string; state: string; storedAt: string };
  /** Runs are keyed by the task they execute. */
  taskId: string;
  taskTitle: string;
  projectId: string;
  runner: Runner;
  runnerProfile?: string;
  runnerHarness?: string;
  model: string;
  runnerEffort?: string;
  runnerFallbackReason?: string;
  lane: Lane;
  leaseState: LeaseState;
  /** Canonical runtime-store state, before the display lease is normalized. */
  leaseStateRaw?: string;
  /** Verified OS process identity, not inferred from the lease row. */
  processRunning?: boolean;
  /** True when the work was picked up by hand in a live session, not handed out by the daemon. */
  handRun?: boolean;
  outcome: RunOutcome;
  /** Elapsed wall-clock seconds for the active/last attempt. */
  elapsedSec: number;
  /** Seconds since the last protocol event — feeds the liveness indicator. */
  sinceLastEventSec: number;
  liveness: Liveness;
  attemptCount: number;
  /** The canonical attempt currently owned by this run, when one is active. */
  activeAttemptId?: string;
  terminal?: boolean;
  error?: string | null;
  lastHeartbeatAt?: string | null;
  /** Direct aliases used by compact run readbacks. */
  lastMessageAt?: string | null;
  lastToolProgressAt?: string | null;
  messageAgeSec?: number | null;
  toolProgressAgeSec?: number | null;
  activityCaptureState?: string;
  activityCaptureReason?: string;
  nextWakeAt?: string | null;
  workspacePath?: string;
  workspaceMode?: string;
  /** Optional canonical activity readback; absent means the server cannot report it. */
  activity?: RunActivityFreshness;
  /** Optional per-run control projection from the provider/runtime authority. */
  controls?: RunControlProjection;
}

export interface Attempt {
  /** Stable runtime-store identity. `n` is only the display sequence. */
  id?: string;
  n: number;
  runner?: string;
  lane?: "execute" | "review";
  outcome: RunOutcome;
  durationSec: number;
  startedAt: string;
  finishedAt?: string;
}

export interface RunEvent {
  ts: string;
  id?: string;
  /** Readable worker message or tool activity, independent of lease liveness. */
  activity?: boolean;
  /** Protocol event kind (filtered, not raw JSONL). */
  kind: string;
  text: string;
  level?: "info" | "warn" | "error";
}

export interface RunDetail extends RunSummary {
  workspacePath: string;
  attempts: Attempt[];
  events: RunEvent[];
  authorization?: {
    source: string;
    actor: string;
    trigger: string;
    project_automation_enabled: boolean;
    created_at: string;
  };
  identity?: {
    registered_repo_path?: string;
    repo_root?: string;
    workspace_path: string;
    workspace_mode: string;
    runner: string;
    branch?: string;
    head?: string;
  };
  session?: {
    session_ref: string;
    state: string;
    resumable: boolean;
    last_seen_at: string;
    last_error?: string;
  };
  resume?: { supported: boolean; command?: string; reason?: string };
  /** Distinct capability/readback aliases accepted while older servers roll forward. */
  capabilities?: RunActionCapability[];
  actionReadback?: RunActionReadback;
  checkpoint?: RunCheckpoint;
  delivery?: {
    summary?: string;
    verification?: string;
    proofStatus: string;
    artifact?: string;
  };
}

// ----------------------------------------------------------------------------
// Work: epics & task contracts
// ----------------------------------------------------------------------------

export interface EpicSummary {
  id: string;
  title: string;
  counts: Record<TaskStatus, number>;
}

export interface WaveTaskSummary {
  id: string;
  title: string;
  group: string;
  status: string;
  state: TaskState;
  proof: string;
  workLevel?: "light" | "standard" | "demanding";
  effectiveExecute?: TaskRoutePreview;
  effectiveReview?: TaskRoutePreview;
}

export interface WaveSummary {
  id: string;
  title: string;
  status: string;
  /** Most urgent member state; `reason` counts the members. */
  state: TaskState;
  expectedOutcome?: string | null;
  body?: string;
  landedAt?: string | null;
  memberIds: string[];
  members: WaveTaskSummary[];
  counts: Record<string, number>;
  authorization: {
    state: "disarmed" | "armed" | "paused" | "stale";
    stale: boolean;
    action: string;
    fingerprint?: string;
    authorizedFingerprint?: string | null;
    actor?: string | null;
    at?: string | null;
  };
  brief: WaveBrief;
  recovery?: RecoveryDiagnosis;
}

/** Recorded list facts; start readiness is checked by the wave review. */
export interface WaveListItem {
  id: string;
  title: string;
  summary?: string;
  status: string;
  state: TaskState;
  authorization: string;
  landedAt?: string | null;
  memberCount: number;
  doneCount: number;
  liveRun?: boolean;
  reviewWait?: boolean;
  recovery?: RecoveryDiagnosis;
  /** Newest write to any member task (RFC3339). */
  lastTouched?: string;
  /** Unfinished and untouched for the dormant window; hidden by default. */
  dormant?: boolean;
}

/** One archived task or wave from GET /api/archived (read-only history). */
export interface ArchivedItem {
  id: string;
  kind: "task" | "wave";
  title: string;
  status: string;
  epicId: string;
  waveId: string;
  closedAt: string;
  path: string;
}

export interface ArchivedList {
  count: number;
  items: ArchivedItem[];
}

export interface ReviewBatch {
  waves: ReviewBatchWave[];
  unwaved: TaskCapsule[];
}

export interface ReviewBatchWave {
  waveId: string;
  title: string;
  authorization: WaveSummary["authorization"];
  readyForReview: boolean;
  members: TaskCapsule[];
}

export interface WaveTaskDeliveryState {
  taskId: string;
  title: string;
  taskHref: string;
  implementation: "absent" | "present";
  proof: string;
  review: string;
  landing: string;
  documentation: string;
  firstActionableFailure?: string;
}

export interface WaveArtifactCard {
  taskId: string;
  taskHref: string;
  kind: string;
  priority: number;
  summary: string;
  acceptanceIds: string[];
  evidenceRef: string;
  artifactRef?: string;
  evidenceHref: string;
}

export interface WaveBrief {
  schema: "tusker.wave-brief/v1";
  waveId: string;
  title: string;
  waveHref: string;
  expectedOutcome?: string;
  sectionOrder: [
    "outcome",
    "seeIt",
    "landed",
    "reworkParked",
    "humanAction",
    "documentation",
  ];
  outcome: {
    summary: string;
    fullyDrained: boolean;
    counts: Record<string, number>;
    tasks: WaveTaskDeliveryState[];
  };
  seeIt: WaveArtifactCard[];
  landed: Array<{
    taskId: string;
    title: string;
    taskHref: string;
    commit?: string;
    target?: string;
  }>;
  reworkParked: Array<{
    taskId: string;
    title: string;
    taskHref: string;
    state: string;
    firstActionableFailure: string;
    affectedTaskIds: string[];
  }>;
  humanAction: Array<{
    gateId: string;
    gateHref: string;
    action: string;
    owner?: string;
    why?: string;
    resumeId: string;
    blockedTaskIds: string[];
  }>;
  documentation: Array<{
    taskId: string;
    taskHref: string;
    node: string;
    nodeHref: string;
    state: string;
  }>;
}

export interface TaskCapsule {
  id: string;
  projectId?: string;
  title: string;
  /** Owning wave is landed/closed; done work must not enter Land selection. */
  waveTerminal?: boolean;
  epicId: string;
  epicTitle: string;
  status: TaskStatus;
  state: TaskState;
  readiness: Readiness;
  priority: Priority;
  risk: Risk;
  hasGate: boolean;
  /** Open human-owned gates only; task status remains independent. */
  openGates?: GateDetail[];
  updatedAt: string;
  rawStatus?: string;
  rawReadiness?: string;
  /** Board-only projection; durable status remains in rawStatus. */
  liveRun?: boolean;
  latestAttemptOutcome?: RunOutcome;
  latestAttemptAt?: string | null;
  recovery?: RecoveryDiagnosis;
  /** Server lifecycle tier: dormant tasks are hidden by default. */
  lifecycle?: "active" | "dormant" | "closed";
  lastTouched?: string;
  /** Why a parked (idea) task waits. */
  parkReason?: string;
}

export interface AcceptanceRow {
  id: string;
  text: string;
  proof: ProofStatus;
}

/** Server-derived contract for one open human-owned gate. */
export interface HumanAction {
  kind: string;
  rawKind: string;
  title: string;
  action: string;
  whyAgentCannot: string;
  completionCondition: string;
  gateId: string;
  materialRevision: string;
  blockedTaskIds?: string[];
  covers: string[];
  acceptance: AcceptanceRow[];
  messageId?: string;
  body?: string;
  askedAt?: string;
  recipientLabel?: string;
  taskId?: string;
  yieldSender?: boolean;
  requestId?: string;
}

export type AgentAccessApprovalState =
  "pending" | "allowed" | "denied" | "expired" | "cancelled";

/** Safe projection of one native permission request. Raw arguments never cross this boundary. */
export interface AgentAccessApproval {
  requestId: string;
  projectId: string;
  taskId?: string;
  attemptId: string;
  executionId?: string;
  sessionId: string;
  nativeRequestId: string;
  route: string;
  policyFingerprint: string;
  tool: string;
  argsDigest: string;
  redactedArguments: unknown;
  workingDirectory?: string;
  targets?: string[];
  reason?: string;
  nativeOptionId: string;
  nativeOptionKind: string;
  state: AgentAccessApprovalState;
  stateRevision: number;
  expiresAt: string;
  liveUntil?: string;
  decision?: string;
  decisionActor?: string;
  decisionAt?: string;
  terminalReason?: string;
  createdAt: string;
  updatedAt: string;
}

export interface AgentAccessApprovalResponse {
  ok?: boolean;
  refused?: boolean;
  reason?: string;
  approval?: AgentAccessApproval;
}

export interface VerificationRow {
  id: string;
  command: string;
  result: "pass" | "fail" | "pending";
  detail?: string;
}

export interface EvidenceCard {
  id: string;
  label: string;
  kind: "file" | "log" | "image" | "link" | "diff";
  ref: string;
  href?: string;
  availability: "available" | "expired" | "missing";
  expiredAt?: string;
  kept: boolean;
}

export interface TaskDetail extends TaskCapsule {
	architect?: string;
	origin?: string;
	/** Canonical authored task contract, including implementation guidance and non-goals. */
	body?: string;
  authoringProvenance?: {
    source: string;
    conversation_id?: string;
    host?: string;
    captured_at: string;
    binding_state: "bound" | "unbound";
  };
  contacts?: AgentContact[];
  contactBindings?: AgentContactBinding[];
  identityError?: string;
  messages?: AgentMessage[];
  artifactsKeep?: boolean;
  artifactsAvailability?: string;
  artifactsExpiredAt?: string;
  authoredWorkLevel?: "light" | "standard" | "demanding";
  authoredReviewLevel?: "light" | "standard" | "demanding";
  authoredReviewReason?: string;
  authoredExecuteProfile?: string;
  authoredReviewProfile?: string;
  stateRevision?: string;
  effectiveExecute?: TaskRoutePreview;
  effectiveReview?: TaskRoutePreview;
  /** Intent, rendered as prose (markdown). */
  intent: string;
  acceptance: AcceptanceRow[];
  nonGoals: string[];
  verification: VerificationRow[];
  evidence: EvidenceCard[];
  knowledgeDelta?: string;
  deps: Array<{ id: string; title: string; status: TaskStatus }>;
  gates: Array<{ id: string; kind: GateKind; owner: string }>;
  humanAction?: HumanAction;
  humanActions?: HumanAction[];
  agentAccessApprovals?: AgentAccessApproval[];
  runHistory: RunSummary[];
  runDirective?: {
    state: "queued" | "consumed" | "lapsed";
    actor: string;
    createdAt: string;
    expiresAt: string;
    reason?: string;
  };
}

export interface AgentContact {
  projectId: string;
  taskId: string;
  role: "architect" | "origin" | "peer";
  name?: string;
  address: { kind: "task" | "execution"; id: string };
  generation: number;
}

export interface AgentContactBinding {
  contact: AgentContact;
  state: "bound" | "unbound" | string;
  reason?: string;
  provider?: string;
  execution?: {
    execution_id?: string;
    effective_display_name?: string;
    effective_provider_session_id?: string;
    session_ref?: string;
    attempt_id?: string;
  };
}

export interface AgentMessage {
  id: string;
  sender: string;
  recipient: { kind: "task" | "execution"; id: string };
  kind: "question" | "answer" | "instruction" | "wave_result" | "notice";
  body: string;
  replyTo?: string;
  replyRequired: boolean;
  yieldSender: boolean;
  state: string;
  transportState: string;
  createdAt: string;
}

export interface TaskRoutePreview {
  work_level?: string;
  profile?: string;
  harness?: string;
  model?: string;
  effort: string;
  source?: string;
  reason?: string;
  fallbacks?: string[];
  access?: AgentAccessV1;
  resolved_access?: ResolvedAccess;
  blockers: string[];
}

export interface GateDetail {
  id: string;
  kind: GateKind;
  rawKind: string;
  title: string;
  status: string;
  owner: string;
  satisfied: boolean;
  blocking: boolean;
  blocks: string[];
  reason?: string;
  updatedAt?: string;
  question?: string | null;
  ask?: string | null;
  path?: string | null;
  specTitle?: string | null;
  specPath?: string | null;
  action?: string;
  whyAgentCannot?: string;
  completionCondition?: string;
  humanOwned?: boolean;
}

export interface EvidenceDoc {
  id: string;
  taskId: string;
  title: string;
  kind: string;
  status: string;
  covers: string[];
  artifactPaths: string[];
  createdBy: string;
  createdAt: string;
  acceptedBy?: string;
  acceptedAt?: string;
  summary?: string;
  relativePath: string;
}

export interface DecisionDoc {
  id: string;
  title: string;
  epicId: string;
  status: string;
  decision: string;
  decidedBy?: string;
  decidedAt?: string;
  workStreams: string[];
  relativePath: string;
}

export interface FeedbackDoc {
  id: string;
  date: string;
  actor: string;
  slug: string;
  relativePath: string;
  context: string;
  friction: string;
  productIdea: string;
  impact: string;
  related: string[];
  theme?: string;
  priorityHint?: string;
  affectedCommand?: string;
  fields: Record<string, string>;
}

export interface RunTurn {
  attempt_id: string;
  project_id: string;
  record_id: string;
  turn_id: string;
  turn_index: number;
  session_ref: string;
  status: string;
  input_tokens: number;
  output_tokens: number;
  total_tokens: number;
  lease_generation?: number;
  started_at: string;
  completed_at: string;
  last_event_at: string;
  last_error: string;
}

export interface AttemptDetail {
  id: string;
  taskId: string;
  projectId: string;
  runner: string;
  lane: string;
  outcome: RunOutcome;
  startedAt: string;
  finishedAt?: string;
  durationSec: number;
  workspacePath?: string;
  branchName?: string;
  pullRequestUrl?: string;
  promptPath?: string;
  eventSinkPath?: string;
  rawLogPath?: string;
  statusPath?: string;
  lastError?: string;
  logsSummary?: string;
  finalSummary?: string;
  turns: RunTurn[];
  events: RunEvent[];
}

// ----------------------------------------------------------------------------
// Docs / reader-editor
// ----------------------------------------------------------------------------

export interface DocOutlineEntry {
  level: 2 | 3;
  text: string;
  slug: string;
}

export interface DocMeta {
  path: string;
  title: string;
  kind: DocKind;
  updatedAt: string;
  /** Structured frontmatter facts, shown as typed controls (never raw YAML). */
  frontmatter: Array<{
    key: string;
    value: string;
    locked: boolean;
    lockReason?: string;
  }>;
}

export interface DocContent extends DocMeta {
  /** Round-tripped markdown source. */
  markdown: string;
  outline: DocOutlineEntry[];
  /** CAS token; a save carrying a stale rev is rejected (packet §4.6). */
  rev: string;
}

export interface DocListEntry {
  path: string;
  title: string;
  kind: DocKind;
  updatedAt: string;
}

// ----------------------------------------------------------------------------
// Daemon / global status
// ----------------------------------------------------------------------------

export interface DiskPressureConfig {
  enabled: boolean;
  min_free_bytes: number;
  min_free_percent: number;
  source: string;
}

export interface DiskPressureFilesystem {
  kind: string;
  path: string;
  filesystem_path: string;
  filesystem_id?: string;
  available_bytes: number;
  available_percent: number;
  total_bytes: number;
  effective_threshold_bytes: number;
  warning_threshold_bytes: number;
  state: string;
  checked_at?: string;
  error?: string;
}

export interface DiskPressureStatus {
  state: string;
  enabled: boolean;
  dispatch_paused: boolean;
  warning: boolean;
  recovered: boolean;
  checked_at?: string;
  reason?: string;
  min_free_bytes: number;
  min_free_percent: number;
  effective_threshold_bytes: number;
  warning_threshold_bytes: number;
  filesystems: DiskPressureFilesystem[];
  config: DiskPressureConfig;
}

export interface DaemonStatus {
  connected: boolean;
  addr: string;
  activeRuns: number;
  maxActiveRuns?: number;
  queuedTasks: number;
  daemonAlive?: boolean;
  daemonDownReason?: string | null;
  daemonPid?: number;
  daemonStartedAt?: string | null;
  daemonLastPollAt?: string | null;
  diskPressure?: DiskPressureStatus;
  persistentEscalationBanner?: boolean;
  crashLoop?: {
    open: boolean;
    reason?: string;
    summary?: string;
    opened_at?: string;
    last_checked_at?: string;
    last_restart_cause?: string;
    restart_count?: number;
    window_seconds?: number;
    burst?: number;
  } | null;
  invariantCircuit?: {
    open: boolean;
    reason?: string;
    summary?: string;
    opened_at?: string;
    last_checked_at?: string;
    violations?: Array<{
      check: string;
      detail: string;
      project_id?: string;
      record_id?: string;
      item_id?: string;
      lane?: string;
      lease_state?: string;
      fields?: Record<string, unknown>;
    }>;
  } | null;
}

export type RunnerConformanceResult =
  "pass" | "fail" | "unsupported" | "blocked" | "not_run";

export type AccessControl =
  | "workspace_write"
  | "reference_read"
  | "reference_write"
  | "private_read_deny"
  | "private_write_deny"
  | "network"
  | "destructive_approval"
  | "review_only";

export interface AgentAccessFolder {
  path: string;
  access: "read" | "write";
}
export interface AgentAccessV1 {
  schema: "tusker.agent-access/v1";
  mode: "work_in_projects" | "review_only";
  network: boolean;
  destructive_actions: "ask" | "deny";
  folders: AgentAccessFolder[];
  private_folders: string[];
}
export interface ControlSupport {
  control: AccessControl;
  mechanism: "native_setting" | "native_hook" | "advisory" | "unsupported";
  coverage: string;
  evidence: string[];
}
export type CommandBehavior = "automatic" | "ask" | "block";
export interface CommandRule {
  id: string;
  behavior: CommandBehavior;
  examples: string[];
  coverage: string;
}
export interface CommandPolicy {
  routine: CommandBehavior;
  destructive: CommandBehavior;
  catastrophic: CommandBehavior;
  private: CommandBehavior;
  outside_workspace: CommandBehavior;
  review_write: CommandBehavior;
  rules?: CommandRule[];
}
export interface ResolvedAccess {
  requested: AgentAccessV1 | string;
  effective: Record<string, unknown>;
  folders?: AgentAccessFolder[];
  references?: string[];
  private_folders?: string[];
  controls: ControlSupport[];
  command_policy?: CommandPolicy;
  state: "ready" | "needs_setup" | "unsupported" | "stale";
  issues: Array<{
    code: string;
    field: string;
    message: string;
    remedy: string;
  }>;
  fingerprint: string;
}

export interface RunnerConformanceReport {
  schema: "tusker.runner-conformance/v1";
  harness_id: string;
  provider: string;
  transport: "cli" | "acp_stdio";
  executable?: string;
  executable_identity?: string;
  version?: string;
  preset: string;
  live: boolean;
  ready: boolean;
  valid_until?: string;
  profile_id?: string;
  configuration_hash?: string;
  model?: string;
  effort?: string;
  next_step?: string;
  cases: Array<{
    id: string;
    result: RunnerConformanceResult;
    evidence?: string;
  }>;
  access?: ResolvedAccess;
}

export interface RunnerCatalogModel {
  model: string;
  display_name?: string;
  description?: string;
  efforts: string[];
  default: boolean;
  default_known: boolean;
  default_effort?: string;
  visibility: string;
  hidden: boolean;
}

export interface RunnerCatalogOption {
  id: string;
  label: string;
  kind: string;
  values?: string[];
  default?: string;
}

export interface RunnerCatalogHarness {
  harness: string;
  display_name: string;
  group: string;
  transports: string[];
  source: string;
  version?: string;
  executable_detected?: boolean;
  available: boolean;
  discovery_state: string;
  discovery_source?: string;
  last_checked?: string;
  error?: string;
  error_kind?:
    "unsupported" | "authentication" | "timeout" | "implementation" | string;
  manual_entry: boolean;
  models?: RunnerCatalogModel[];
  options?: RunnerCatalogOption[];
  access_controls?: ControlSupport[];
}

export interface RunnerCatalog {
  schema: "tusker.runner-catalog/v1";
  observed_at: string;
  harnesses: RunnerCatalogHarness[];
}

export interface ModelLevelProfile {
  disabled?: boolean;
  display_name?: string;
  eligible_tiers: Array<"light" | "standard" | "demanding">;
  harness: string;
  model: string;
  effort: string;
  permission_preset?: string;
  access?: AgentAccessV1;
}

export interface ModelLevelValue {
  profiles: string[];
  source: string;
  overridden: boolean;
}

export interface ModelLevelsReport {
  schema: "tusker.model-levels/v1";
  revision: string;
  profiles: Record<string, ModelLevelProfile>;
  profile_states: Record<
    string,
    "configured_unverified" | "tested" | "disabled" | "unavailable"
  >;
  profile_references: Record<string, string[]>;
  reference_check_complete: boolean;
  levels: Array<{
    level: "light" | "standard" | "demanding";
    execute: ModelLevelValue;
    review: ModelLevelValue;
  }>;
  private_folders?: string[];
}

export interface WorkMeasurementSource {
 project_id: string; task_id?: string; attempt_id?: string; file: string;
 event_id?: string; turn_id?: string; start_line?: number; end_line?: number;
 availability: string; reason?: string;
}
export interface WorkMeasurementValue { value: number | null; availability: string; reason?: string; sources: WorkMeasurementSource[] }
export interface WorkMeasurementAttempt {
 attempt_id: string; parent_attempt_id?: string; outcome: string; provider?: string;
 session_id?: string; model?: string; effort?: string; started_at?: string; finished_at?: string;
 configuration: WorkMeasurementSource; sources: WorkMeasurementSource[]; diagnostics: string[];
 attribution: { state: string; basis: string; confidence: string };
 usage: { id: string; total_tokens: WorkMeasurementValue; input_tokens: WorkMeasurementValue; output_tokens: WorkMeasurementValue; sources: WorkMeasurementSource[] }[];
}
export interface WorkMeasurementSummary {
 measurement: { schema: string; collector_version: string; captured_at: string; project_id: string; complete: boolean; diagnostics: string[];
 tasks: { task_id: string; state: string; attempts: WorkMeasurementAttempt[]; diagnostics: string[]; sources: WorkMeasurementSource[] }[] };
 metrics: { tokens: WorkMeasurementValue; human_turns: WorkMeasurementValue; calendar_seconds: WorkMeasurementValue; active_seconds: WorkMeasurementValue; waiting_seconds: WorkMeasurementValue; api_equivalent_usd: WorkMeasurementValue };
 offset: number; limit: number; collectedAttempts: number;
 evidence: EvidenceCard[]; corrections: FeedbackDoc[]; verification: TaskDetail["verification"];
}

export interface FeedbackImprovement {
 schema: string; id: string; projectKey: string; groupKey: string; revision: string;
 topic: string; problem: string; examples: string[]; uncertainties: string;
 expectedImpact: string; smallestChange: string; scope: string;
 qualityGuardrail: string; measurementPlan: string; singleIssueReason?: string;
 sources: Array<{ kind: "note" | "signal" | "evaluation"; ref: string; missing?: boolean }>;
 review: { decision: "pending" | "accepted" | "rejected" | "deferred"; actor?: string; time?: string; reason?: string };
 application?: { reference: string; actor: string; time: string };
 measurement: { outcome: "not_measured" | "improved" | "regressed" | "inconclusive"; report?: string; rubric?: string; cohort?: string };
 createdBy: string; createdAt: string;
}
