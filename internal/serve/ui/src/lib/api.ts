/*
  API seam.

  Every screen reads data through this module. Production mode uses the daemon's
  JSON API. The return types are the contract and must not change.
  Keep this client aligned with cmd/tusker/serve_command.go.
*/

import type {
  DocgraphDocDetail,
  DocgraphResponse,
  DocgraphSavePayload,
  DocgraphSaveResponse,
  DocSaveConflict,
  DocSaveDefect,
} from "@/features/knowledge/types";
import type { TaskCreateBody, TaskEditBody } from "@/features/product/taskAuthoring";
import type { NowUnitDetail, NowView } from "@/features/now/types";
import type {
  ArchivedList,
  WorkMeasurementSummary,
  DaemonStatus,
  ActionResult,
  ConfigResolution,
  SetupDoctorResult,
  AttemptDetail,
  DecisionDoc,
  DocContent,
  DocListEntry,
  EpicSummary,
  EvidenceDoc,
  FactoryOperationsProjection,
  FeedbackDoc,
  FeedbackImprovement,
  GateDetail,
  InterruptResult,
  NeedItem,
  ProjectSummary,
  ProjectAutomationReport,
  ProjectRegistrationResult,
  RedriveResult,
  RecoveryResult,
  RunAction,
  RunActionResult,
  RunDetail,
  RunSummary,
  ReviewBatch,
  RunnerConformanceReport,
  RunnerCatalog,
  ModelLevelsReport,
  AgentAccessV1,
  AgentAccessApproval,
  AgentAccessApprovalResponse,
  TaskCapsule,
  TaskDetail,
  WaveSummary,
  WaveListItem,
  WaveReview,
  DirectStartResult,
  ExecutionGraph,
  ExecutionInbox,
  ProcessList,
  ExecutionTimeline,
  ExecutionBindingPreview,
} from "@/types/domain";

export type ServeCapabilityClass =
  | "authoritative_mutable"
  | "authoritative_read_only"
  | "cached_projection"
  | "local_preference"
  | "unavailable";
export interface ServeCapability { id: string; class: ServeCapabilityClass; mutable?: boolean; description: string }
export interface ServeCapabilities { schema: string; capabilities: ServeCapability[] }

export interface RunnerConformanceDraft {
  id: string;
  model: string;
  effort: string;
  access?: AgentAccessV1;
}

export interface ProjectRebindResult extends ActionResult {
  rebind?: {
    dry_run?: boolean;
    retained_queued_count?: number;
  };
}

type ServeCapabilityBootstrap = { capability: string; operatorActor?: string };
let capabilityPromise: Promise<ServeCapabilityBootstrap> | null = null;

export function resetServeCapabilityCache(): void {
  capabilityPromise = null;
}

async function serveCapability(): Promise<string> {
	if (capabilityPromise === null) {
		capabilityPromise = fetch("/api/capability", { headers: { accept: "application/json" }, credentials: "same-origin" })
		  .then(async (res) => {
			if (!res.ok) throw new ApiError(res.status, `GET /api/capability → ${res.status}`);
			const payload = await res.json() as { capability?: string; operatorActor?: string };
			if (!payload.capability) throw new ApiError(500, "Serve capability bootstrap was empty");
			return { capability: payload.capability, operatorActor: payload.operatorActor };
		  })
		  .catch((error) => { capabilityPromise = null; throw error; });
	}
	return (await capabilityPromise).capability;
}

async function serveOperatorActor(): Promise<string> {
	if (capabilityPromise === null) {
		await serveCapability();
	}
	const actor = (await capabilityPromise)?.operatorActor?.trim();
	if (!actor) throw new ApiError(412, "Serve operator identity is not configured; start Serve with --by human:<name>");
	return actor;
}

async function capabilityAuthRefusal(response: Response): Promise<boolean> {
  if (response.status !== 403) return false;
  const payload = await response.clone().json().catch(() => null) as { reason?: string; error?: string } | null;
  return /serve capability/i.test(payload?.reason ?? payload?.error ?? "");
}

async function capabilityFetch(
  input: RequestInfo | URL,
  init: RequestInit,
  retried = false,
): Promise<Response> {
  const capability = await serveCapability();
  const headers = new Headers(init.headers);
  headers.set("X-Tusker-Capability", capability);
  const response = await fetch(input, { ...init, headers });
  if (!retried && await capabilityAuthRefusal(response)) {
    resetServeCapabilityCache();
    return capabilityFetch(input, init, true);
  }
  return response;
}

async function real<T>(path: string): Promise<T> {
  const res = await fetch(`/api${path}`, { headers: { accept: "application/json" } });
  if (!res.ok) {
    const contentType = res.headers.get("content-type") ?? "";
    const detail = contentType.includes("json") ? "" : " (non-JSON response)";
    throw new ApiError(res.status, `GET /api${path} → ${res.status}${detail}`);
  }
  return (await res.json()) as T;
}

/**
 * The one mutating call: POST an action and return its JSON body. A refusal is
 * carried in the body (ok/refused/reason), NOT necessarily a non-2xx. Convert
 * it here so every caller observes refusal as a rejected mutation.
 */
async function post<T extends { ok?: boolean; refused?: boolean; reason?: string; issue?: { code?: string } }>(path: string, body?: unknown, accept = true): Promise<T> {
  const res = await capabilityFetch(`/api${path}`, {
    method: "POST",
    headers: { accept: "application/json", "content-type": "application/json" },
    credentials: "same-origin",
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const capabilityRefused = !res.ok && await capabilityAuthRefusal(res);
  const payload = await res.json().catch(() => null) as (T & { error?: string }) | null;
  if (!res.ok) {
    if (payload && !capabilityRefused && (payload.refused === true || payload.ok === false)) {
      throw new ActionRefusalError(payload, res.status);
    }
    throw new ApiError(res.status, responseFailureMessage(payload, `POST /api${path} → ${res.status}`));
  }
  if (payload === null) throw new ApiError(502, `POST /api${path} returned no JSON result`);
  return accept ? requireAccepted(payload) : payload;
}

function responseFailureMessage(payload: unknown, fallback: string): string {
  if (!payload || typeof payload !== "object") return fallback;
  const value = payload as { reason?: string; error?: string; next_step?: string; cases?: Array<{ id?: string; result?: string; evidence?: string }> };
  if (value.reason || value.error) return value.reason || value.error || fallback;
  if (value.next_step) return value.next_step;
  const failed = value.cases?.find((item) => item.result === "fail" || item.result === "blocked");
  return failed ? `${failed.id || "request"}: ${failed.evidence || failed.result}` : fallback;
}

export function withProject(path: string, projectId?: string): string {
  if (!projectId) return path;
  return `${path}${path.includes("?") ? "&" : "?"}project=${encodeURIComponent(projectId)}`;
}

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

function isWaveReview(response: WaveReview | { refused?: boolean; reason?: string }): response is WaveReview {
  return "schema" in response && response.schema === "tusker.wave-review/v1";
}

/** A mutation reached Serve, but the control plane declined it in-band. */
export type ActionFailureKind = "refused" | "validation";
export class ActionRefusalError<T extends { reason?: string; refused?: boolean; ok?: boolean; issue?: { code?: string } }> extends ApiError {
  readonly kind: ActionFailureKind;
  constructor(public result: T, status = 409) {
    super(status, result.reason || "The control-plane refused this action.");
    this.name = "ActionRefusalError";
    this.kind = /invalid|validation|required/i.test(result.issue?.code ?? "") ? "validation" : "refused";
  }
}

/** Convert the wire-level action union into an accepted mutation or a typed refusal. */
export function requireAccepted<T extends { reason?: string; refused?: boolean; ok?: boolean }>(result: T): T {
  if (result.refused === true || result.ok === false) throw new ActionRefusalError(result);
  return result;
}


/**
 * A refused document save. Unlike the read/action endpoints, the doc-save PUT
 * uses HTTP status to distinguish an on-disk conflict (409) from header-rule
 * defects (422); both carry a structured body the UI surfaces inline, so this
 * error preserves that body rather than collapsing it to a message string.
 */
export class DocSaveError extends ApiError {
  constructor(
    status: number,
    message: string,
    public conflict?: DocSaveConflict,
    public defects?: DocSaveDefect[],
  ) {
    super(status, message);
    this.name = "DocSaveError";
  }
}

// ----------------------------------------------------------------------------
// Reads
// ----------------------------------------------------------------------------

export const api = {
	agentMessage: (body: { projectId: string; recipientKind: string; recipientId: string; originTaskId: string; body: string; kind?: string; replyTo?: string; replyRequired?: boolean; yieldSender?: boolean; idempotencyKey?: string }) =>
		serveOperatorActor().then((sender) => post<{ ok: boolean; refused?: boolean; reason?: string }>("/messages", { ...body, sender, idempotencyKey: body.idempotencyKey ?? crypto.randomUUID() })),
  capabilities: (): Promise<ServeCapabilities> => real("/capabilities"),
  runnerConformance: (harness: string, preset: string, live = false, exercise = "", projectId?: string, draft?: RunnerConformanceDraft, setup = false): Promise<RunnerConformanceReport> => {
    const path = withProject(`/runner/conformance?harness=${encodeURIComponent(harness)}&preset=${encodeURIComponent(preset)}&exercise=${encodeURIComponent(exercise)}`, projectId);
    if (!live && !setup) return real(path);
    return post<RunnerConformanceReport & { ok?: boolean }>(path, { harness, preset, exercise, ...(draft ? { draft: true, draftId: draft.id, model: draft.model, effort: draft.effort, ...(draft.access ? { access: draft.access } : {}) } : {}), ...(setup ? { setup: true } : {}) });
  },
  modelCatalog: (refresh = false): Promise<RunnerCatalog> => real(`/models/catalog${refresh ? "?refresh=1" : ""}`),
  modelLevels: (projectId?: string, scope = "project"): Promise<ModelLevelsReport> => real(withProject(`/models?scope=${encodeURIComponent(scope)}`, projectId)),
  modelLevelsSet: (level: string, lane: string, profiles: string[], revision: string, scope = "project", projectId?: string): Promise<ModelLevelsReport> =>
    post<ModelLevelsReport & { ok?: boolean }>(withProject("/models", projectId), { action: "set", scope, level, lane, profiles, revision }),
  modelLevelsReset: (level: string, lane: string, revision: string, scope = "project", projectId?: string): Promise<ModelLevelsReport> =>
    post<ModelLevelsReport & { ok?: boolean }>(withProject("/models", projectId), { action: "reset", scope, level, lane, revision }),
  modelProfileSet: (profile: { name: string; displayName?: string; eligibleTiers?: string[]; harness: string; model: string; effort: string; preset?: string; access?: AgentAccessV1 }, revision: string, scope = "global", projectId?: string): Promise<ModelLevelsReport> =>
    post<ModelLevelsReport & { ok?: boolean }>(withProject("/models", projectId), { action: "profile-set", scope, ...profile, revision }),
	modelPrivateFoldersSet: (privateFolders: string[], revision: string, scope = "global", projectId?: string): Promise<ModelLevelsReport> =>
		post<ModelLevelsReport & { ok?: boolean }>(withProject("/models", projectId), { action: "private-folders", scope, privateFolders, revision }),
	modelProfileLifecycle: (action: "profile-disable" | "profile-enable" | "profile-remove", name: string, revision: string, scope = "global", projectId?: string): Promise<ModelLevelsReport> =>
		post<ModelLevelsReport & { ok?: boolean }>(withProject("/models", projectId), { action, scope, name, revision }),
  executions: (params: Record<string, string | undefined>, projectId?: string): Promise<ExecutionGraph> => {
    const query = new URLSearchParams(Object.entries(params).filter(([, value]) => value) as [string, string][]).toString();
    return real(withProject(`/executions${query ? `?${query}` : ""}`, projectId));
  },
  // GET /api/processes, POST /api/processes/stop — the Tusker process inventory.
  processes: (projectId?: string): Promise<ProcessList> => real(withProject("/processes", projectId)),
  processStop: (id: number, projectId?: string) => post<{ ok: boolean; refused?: boolean; reason?: string }>("/processes/stop", { id, projectId }),
  executionInbox: (projectId?: string): Promise<ExecutionInbox> => real(withProject("/executions/inbox", projectId)),
  executionTimeline: (execution: string, params: Record<string, string | undefined>, projectId?: string): Promise<ExecutionTimeline> => {
    const query = new URLSearchParams({ execution, ...Object.fromEntries(Object.entries(params).filter(([, value]) => value)) }).toString();
    return real(withProject(`/executions/timeline?${query}`, projectId));
  },
  executionRename: (execution: string, name: string, projectId?: string) => post<{ ok: boolean }>(withProject(`/executions/${encodeURIComponent(execution)}/rename`, projectId), { name }),
  executionBindingPreview: (execution: string, taskId: string, projectId?: string): Promise<ExecutionBindingPreview> => real(withProject(`/executions/${encodeURIComponent(execution)}/binding-preview?task_id=${encodeURIComponent(taskId)}`, projectId)),
  executionBind: (execution: string, taskId: string, projectId?: string) => post<{ ok: boolean; proof_boundary: string }>(withProject(`/executions/${encodeURIComponent(execution)}/bind`, projectId), { task_id: taskId }),
  // GET /api/factory-operations?project=
  factoryOperations: (projectId?: string): Promise<FactoryOperationsProjection> =>
    real(withProject("/factory-operations", projectId)),

  waveReview: (projectId: string, waveId: string): Promise<WaveReview> =>
    real<WaveReview | { refused?: boolean; reason?: string }>(`/projects/${encodeURIComponent(projectId)}/waves/${encodeURIComponent(waveId)}/review`).then((review) => {
      if (!isWaveReview(review)) throw new ApiError(502, review.reason || "Wave review returned an invalid response.");
      return review;
    }),

  waveControl: (projectId: string, waveId: string, action: "start" | "pause" | "resume"): Promise<DirectStartResult> =>
    serveOperatorActor().then((actor) => post<DirectStartResult & { ok?: boolean; refused?: boolean }>(`/actions/projects/${encodeURIComponent(projectId)}/waves/${encodeURIComponent(waveId)}/${action}`, { actor, mode: "background" })),

  taskStart: (projectId: string, taskId: string): Promise<DirectStartResult> =>
    serveOperatorActor().then((actor) => post<DirectStartResult & { ok?: boolean; refused?: boolean }>(`/actions/projects/${encodeURIComponent(projectId)}/tasks/${encodeURIComponent(taskId)}/start`, { actor, mode: "background" })),

  // GET /api/daemon
  daemon: (): Promise<DaemonStatus> => real("/daemon"),

  // GET /api/projects
  projects: (): Promise<ProjectSummary[]> => real("/projects"),

  registerProject: (body: { repoRoot: string; vaultRoot?: string }): Promise<ProjectRegistrationResult> =>
    post("/projects", body),

  rebindProject: (
    projectId: string,
    body: { repoRoot: string; vaultRoot?: string; allowDirty?: boolean; confirm?: string; dryRun?: boolean },
  ): Promise<ProjectRebindResult> =>
    post(`/projects/${encodeURIComponent(projectId)}/rebind`, body),

  setProjectAutomation: (projectId: string, enabled: boolean): Promise<ActionResult> =>
    post(`/projects/${projectId}/automation`, { enabled }),

  // GET /api/projects/:id/automation-scope — read-only resume scope plus
  // the toggle audit trail. Reading it enables and arms nothing.
  projectAutomationScope: (projectId: string): Promise<{ ok: boolean; projectId: string; enabled: boolean; automation: ProjectAutomationReport }> =>
    real(`/projects/${encodeURIComponent(projectId)}/automation-scope`),

  setProjectVisibility: (projectId: string, visible: boolean): Promise<ActionResult> =>
    post(`/projects/${encodeURIComponent(projectId)}/visibility`, { visible }),

  setProjectSettings: (
    projectId: string,
    body: { workspaceMode?: string; maxActiveRunsPerProject?: number; key?: string; value?: unknown },
  ): Promise<ActionResult> =>
    post(`/projects/${projectId}/settings`, body),

  // POST /api/projects/:id/icon — stores an operator-uploaded icon that
  // outranks repository discovery; { clear: true } restores discovery.
  setProjectIconImage: (projectId: string, icon: { data: string; mime: string }): Promise<ActionResult> =>
    post(`/projects/${encodeURIComponent(projectId)}/icon`, icon),

  clearProjectIconImage: (projectId: string): Promise<ActionResult> =>
    post(`/projects/${encodeURIComponent(projectId)}/icon`, { clear: true }),

  // HEAD /api/projects/:id/icon — reports whether an uploaded icon is stored.
  projectIconSource: (projectId: string): Promise<"uploaded" | "discovered" | null> =>
    fetch(`/api/projects/${encodeURIComponent(projectId)}/icon`, { method: "HEAD" }).then((res) => {
      if (!res.ok) return null;
      const source = res.headers.get("x-tusker-icon-source");
      return source === "uploaded" || source === "discovered" ? source : null;
    }),

  removeProject: (projectId: string): Promise<ActionResult> =>
    post(`/projects/${encodeURIComponent(projectId)}/remove`),

  // GET /api/config?key=&project= — layered resolution with provenance notes.
  configResolve: (key: string, projectId?: string): Promise<ConfigResolution> =>
    real(withProject(`/config?key=${encodeURIComponent(key)}`, projectId)),

  // POST /api/setup/doctor (read-only audit) or /api/setup/repair (apply
  // deterministic local repairs). Success carries the structured report.
  setupDoctor: (projectId: string, apply: boolean): Promise<SetupDoctorResult> =>
    post(apply ? "/setup/repair" : "/setup/doctor", { projectId }),

  refreshProject: (projectId: string): Promise<ActionResult> =>
    post(`/projects/${projectId}/refresh`),

  // GET /api/needs  (DERIVED, ranked) — optional ?project=
  needs: (projectId?: string): Promise<NeedItem[]> => real(withProject("/needs", projectId)),

  // GET /api/runs?project=
  runs: (projectId?: string): Promise<RunSummary[]> => real(withProject("/runs", projectId)),

  reviewBatch: (projectId?: string): Promise<ReviewBatch> => real(withProject("/review/batch", projectId)),

  // GET /api/runs/:taskId
  workMeasurement: (taskId: string, projectId: string, offset = 0): Promise<WorkMeasurementSummary> => real(withProject(`/work-measurement/${encodeURIComponent(taskId)}?offset=${offset}&limit=25`, projectId)),
  run: (taskId: string, projectId?: string): Promise<RunDetail> => real(withProject(`/runs/${taskId}`, projectId)),

  sayRun: (taskId: string, message: string, idempotencyKey: string, projectId: string): Promise<{ ok: boolean; refused?: boolean; reason?: string }> =>
    serveOperatorActor().then((actor) => post(withProject(`/runs/${encodeURIComponent(taskId)}/say`, projectId), { actor, message, idempotencyKey }, false)),

  continueRun: (taskId: string, message: string, projectId: string): Promise<{ ok: boolean; refused?: boolean; reason?: string }> =>
    serveOperatorActor().then((actor) => post(withProject(`/runs/${encodeURIComponent(taskId)}/continue`, projectId), { actor, message }, false)),

  // POST /api/runs/:taskId/redrive — maps the Retry control to `tusker runs restart --requeue`.
  // The result (requeue or refusal reason) is always returned so the UI can
  // surface it; the daemon must never retire a run behind a stale badge.
  redrive: (taskId: string, projectId?: string): Promise<RedriveResult> =>
    serveOperatorActor().then((actor) => post(withProject(`/runs/${taskId}/redrive`, projectId), { actor })),

  recover: (taskId: string, action: "retry_review" | "recover_unknown" | "rerun_checks" | "adopt_completed", projectId?: string): Promise<RecoveryResult> =>
    serveOperatorActor().then((actor) => post(withProject(`/runs/${taskId}/recover`, projectId), { actor, action })),

  // POST /api/runs/:taskId/acknowledge — retires a settled failed run via the
  // same path as `tusker runs retire`, clearing it from attention. Success
  // returns an ActionResult; a still-active run is refused with 409/400 whose
  // body carries the reason, surfaced here as an ApiError the card restores on.
  acknowledgeRun: async (taskId: string, projectId?: string): Promise<ActionResult> => {
    const path = withProject(`/runs/${taskId}/acknowledge`, projectId);
    const actor = await serveOperatorActor();
    return post<ActionResult>(path, { actor });
  },

  // POST /api/runs/:taskId/interrupt — shares `tusker runs stop --soft` and
  // returns canonical lease/process readback rather than optimistic UI state.
  interrupt: (taskId: string, projectId?: string): Promise<InterruptResult> =>
    post(withProject(`/runs/${taskId}/interrupt`, projectId)),

  /** Read one attempt's own activity; historical attempts never borrow the active tail. */
  attempt: (attemptId: string, projectId?: string): Promise<AttemptDetail> =>
    real(withProject(`/attempts/${encodeURIComponent(attemptId)}`, projectId)),

  /** Control responses are acknowledgements; canonical run readback settles them. */
  runAction: (taskId: string, action: RunAction, projectId?: string): Promise<RunActionResult> =>
    serveOperatorActor().then((actor) => post<RunActionResult>(withProject(`/runs/${encodeURIComponent(taskId)}/${action === "pause" || action === "stop" || action === "start_fresh" ? "control" : "recover"}`, projectId), { actor, action }, false)).then((result) => {
      // A durable stop can be accepted while its owner is still settling;
      // that response is ok:false,pending:true, not a refusal. Refusals still
      // reject so the caller renders the server's reason.
      if (result.refused === true || (result.ok === false && result.pending !== true)) throw new ActionRefusalError(result);
      return result;
    }),

  taskStatus: (taskId: string, body: { status: string; reason?: string; actor?: string; force?: boolean }, projectId?: string): Promise<ActionResult> =>
    serveOperatorActor().then((actor) => post(withProject(`/tasks/${taskId}/status`, projectId), { ...body, actor })),

  discardTask: (
    taskId: string,
    body: { dryRun?: boolean; reason?: string; actor?: string; dependents?: "detach" | "discard" },
    projectId?: string,
  ): Promise<ActionResult> => {
    if (body.dryRun) return post(withProject(`/tasks/${taskId}/discard`, projectId), body);
    return serveOperatorActor().then((actor) => post(withProject(`/tasks/${taskId}/discard`, projectId), { ...body, actor }));
  },

  closeTask: (taskId: string, body: { reason?: string; actor?: string; force?: boolean }, projectId?: string): Promise<ActionResult> =>
    serveOperatorActor().then((actor) => post(withProject(`/tasks/${taskId}/close`, projectId), { ...body, actor })),

  landTask: (taskId: string, body: { branch?: string; from?: string } = {}, projectId?: string): Promise<ActionResult> =>
    serveOperatorActor().then((actor) => post(withProject(`/tasks/${taskId}/land`, projectId), { ...body, actor })),

  landWave: (waveId: string, projectId?: string): Promise<ActionResult> =>
    serveOperatorActor().then((actor) => post(withProject(`/waves/${waveId}/land`, projectId), { actor })),

  gateAction: (
    gateId: string,
    action: "satisfy" | "waive" | "obsolete",
    body: { reason?: string; evidence?: string; evidenceRefs?: string[]; actor?: string; force?: boolean; materialRevision?: string },
    projectId?: string,
  ): Promise<ActionResult> =>
    serveOperatorActor().then((actor) => post(withProject(`/gates/${gateId}/${action}`, projectId), { ...body, actor })),

  addEvidence: (body: Record<string, unknown>, projectId?: string): Promise<ActionResult> =>
    serveOperatorActor().then((actor) => post(withProject("/evidence", projectId), { ...body, actor })),

  improvements: (projectId: string): Promise<FeedbackImprovement[]> =>
    real(withProject("/feedback?improvements=true", projectId)),
  updateImprovement: (proposal: FeedbackImprovement, projectId: string): Promise<ActionResult> =>
    serveOperatorActor().then((actor) => post(withProject("/feedback/improvements", projectId), { id: proposal.id, proposal, actor })),

  addFeedback: (body: Record<string, unknown>, projectId?: string): Promise<ActionResult> =>
    post(withProject("/feedback", projectId), body),

  daemonAction: (action: "start" | "stop" | "resume" | "limits", body: Record<string, unknown> = {}): Promise<ActionResult> =>
    post(`/daemon/${action}`, body),

  purgeRunArtifacts: (): Promise<{ ok: boolean; files: number; bytes: number }> =>
    post("/run-artifacts/purge"),

  // GET /api/now?project= and /api/now/<epic|wave>?project=
  now: (projectId: string): Promise<NowView> =>
    real(withProject("/now", projectId)),

  nowUnit: (projectId: string, unitId: string): Promise<NowUnitDetail> =>
    real(withProject(`/now/${encodeURIComponent(unitId)}`, projectId)),

  // GET /api/archived?project=
  archived: (projectId: string): Promise<ArchivedList> =>
    real(withProject("/archived", projectId)),

  // GET /api/epics?project=
  epics: (projectId?: string): Promise<EpicSummary[]> =>
    real(`/epics${projectId ? `?project=${projectId}` : ""}`),

  waves: (projectId?: string): Promise<WaveSummary[]> =>
    real(`/waves${projectId ? `?project=${projectId}` : ""}`),

  waveList: (projectId: string): Promise<WaveListItem[]> =>
    real(`/waves?project=${encodeURIComponent(projectId)}&view=list`),

  wave: (projectId: string, waveId: string): Promise<WaveSummary> =>
    real(`/waves/${encodeURIComponent(waveId)}?project=${encodeURIComponent(projectId)}`),

  gates: (taskId?: string, projectId?: string): Promise<GateDetail[]> =>
    real(withProject(`/gates${taskId ? `?task=${taskId}` : ""}`, projectId)),

  agentAccessApprovals: (projectId: string, taskId?: string): Promise<{ approvals: AgentAccessApproval[] }> =>
    real(withProject(`/approvals${taskId ? `?task=${encodeURIComponent(taskId)}` : ""}`, projectId)),

  agentAccessApproval: (requestId: string, projectId?: string): Promise<AgentAccessApproval> =>
    real(withProject(`/approvals/${encodeURIComponent(requestId)}`, projectId)),

  agentAccessApprovalRespond: (requestId: string, expectedRevision: number, decision: "allow_once" | "deny", projectId?: string): Promise<AgentAccessApprovalResponse> =>
    post<AgentAccessApprovalResponse>(withProject(`/approvals/${encodeURIComponent(requestId)}/respond`, projectId), { requestId, expectedRevision, decision, ...(projectId ? { projectId } : {}) }),

  evidence: (taskId?: string, projectId?: string): Promise<EvidenceDoc[]> =>
    real(withProject(`/evidence${taskId ? `?task=${taskId}` : ""}`, projectId)),

  decisions: (epicId?: string, projectId?: string): Promise<DecisionDoc[]> =>
    real(withProject(`/decisions${epicId ? `?epic=${epicId}` : ""}`, projectId)),

  feedback: (projectId?: string): Promise<FeedbackDoc[]> =>
    real(withProject("/feedback", projectId)),

  attempts: (taskId?: string, projectId?: string): Promise<AttemptDetail[]> =>
    real(withProject(`/attempts${taskId ? `?task=${taskId}` : ""}`, projectId)),

  // GET /api/tasks?project=
  tasks: (projectId?: string): Promise<TaskCapsule[]> =>
    real(`/tasks${projectId ? `?project=${projectId}` : ""}`),

  // GET /api/tasks/:id
  task: (id: string, projectId?: string): Promise<TaskDetail> => real(withProject(`/tasks/${id}`, projectId)),
  taskRoute: (id: string, body: { revision: string; workLevel?: string | null; reviewLevel?: string | null; reviewReason?: string | null; executeProfile?: string | null; reviewProfile?: string | null }, projectId?: string): Promise<ActionResult> =>
    post<ActionResult>(withProject(`/tasks/${encodeURIComponent(id)}/route`, projectId), body),
  // POST /api/tasks/:id/edit — same semantics as `tusker edit --if-revision`.
  editTask: (id: string, body: TaskEditBody, projectId?: string): Promise<ActionResult> =>
    post<ActionResult>(withProject(`/tasks/${encodeURIComponent(id)}/edit`, projectId), body),
  // POST /api/tasks — same semantics as `tusker new task` (+ `wave add`).
  createTask: (body: TaskCreateBody, projectId?: string): Promise<ActionResult> =>
    post<ActionResult>(withProject("/tasks", projectId), body),

  // GET /api/docs?project=
  docs: (projectId?: string): Promise<DocListEntry[]> =>
    real(`/docs${projectId ? `?project=${projectId}` : ""}`),

  // GET /api/docs/*path
  doc: (path: string, projectId?: string): Promise<DocContent> =>
    real(withProject(`/docs/${encodeURI(path)}`, projectId)),

  // GET /api/docgraph?project= — the documentation corpus + its relation graph.
  docgraph: (projectId?: string): Promise<DocgraphResponse> =>
    real(withProject("/docgraph", projectId)),

  // GET /api/docgraph/doc?project=&subject= — one rendered corpus document.
  docgraphDoc: (projectId: string, subject: string): Promise<DocgraphDocDetail> =>
    real(withProject(`/docgraph/doc?subject=${encodeURIComponent(subject)}`, projectId)),

  // PUT /api/docgraph/doc?project=&subject= — write an edited corpus document.
  // 200 → fresh detail + warnings; 409 → on-disk conflict; 422 → header defects.
  // A refusal is a typed DocSaveError so the reader can surface it inline.
  saveDocgraphDoc: async (
    projectId: string,
    subject: string,
    payload: DocgraphSavePayload,
  ): Promise<DocgraphSaveResponse> => {
    const path = withProject(`/docgraph/doc?subject=${encodeURIComponent(subject)}`, projectId);
    const actor = await serveOperatorActor();
    const res = await capabilityFetch(`/api${path}`, {
      method: "PUT",
      headers: { accept: "application/json", "content-type": "application/json" },
      credentials: "same-origin",
      body: JSON.stringify({ ...payload, actor }),
    });
    if (res.ok) return (await res.json()) as DocgraphSaveResponse;
    const body = (await res.json().catch(() => null)) as
      | (Partial<DocSaveConflict> & { defects?: DocSaveDefect[] })
      | null;
    if (res.status === 409) {
      throw new DocSaveError(res.status, body?.error ?? "The document changed on disk.", {
        error: body?.error ?? "The document changed on disk.",
        code: "DOC_SAVE_CONFLICT",
        current_rev: body?.current_rev ?? "",
      });
    }
    if (res.status === 422) {
      throw new DocSaveError(res.status, body?.error ?? "Save refused.", undefined, body?.defects ?? []);
    }
    throw new ApiError(res.status, body?.error ?? `PUT /api${path} → ${res.status}`);
  },
};
