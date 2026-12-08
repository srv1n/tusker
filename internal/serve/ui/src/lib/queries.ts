/*
  TanStack Query hooks. One hook per read; all keys funnel through `qk` so
  invalidation after an action (resolve a need, retry a run) is centralized.

  Live views are invalidated by /api/stream. The interval remains only as a
  degraded fallback while the stream is disconnected.
*/

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, requireAccepted } from "@/lib/api";
import { isLiveViewVisible, liveRefetchInterval, useLiveRefetchInterval } from "@/lib/stream";
import { projectQueryScope } from "@/lib/queryScope";
import type { AgentAccessApprovalResponse, DirectStartResult, ExecutionBindingPreview, ExecutionGraph, ExecutionInbox, ExecutionTimeline, ProcessList, ProjectSummary, RunAction, RunActionResult, RunDetail, WaveReview } from "@/types/domain";
import type {
  DocgraphDocDetail,
  DocgraphSavePayload,
  DocgraphSaveResponse,
} from "@/features/knowledge/types";
import type { TaskCreateBody, TaskEditBody } from "@/features/product/taskAuthoring";

/** Query-key factory. */
export const qk = {
  daemon: ["daemon"] as const,
  projects: ["projects"] as const,
  config: (key: string, projectId?: string) => ["config", projectId ?? "all", key] as const,
  factoryOperations: (projectId?: string) => ["factory-operations", ...projectQueryScope(projectId)] as const,
  needs: (projectId?: string) => ["needs", ...projectQueryScope(projectId)] as const,
  runs: (projectId?: string) => ["runs", ...projectQueryScope(projectId)] as const,
  reviewBatch: (projectId?: string) => ["review", "batch", ...projectQueryScope(projectId)] as const,
  run: (taskId: string, projectId?: string) => ["run", projectId ?? "all", taskId] as const,
  epics: (projectId?: string) => ["epics", projectId ?? "all"] as const,
  waves: (projectId?: string) => ["waves", projectId ?? "all"] as const,
  waveList: (projectId: string) => ["wave-list", projectId] as const,
  wave: (projectId: string, waveId: string) => ["wave", projectId, waveId] as const,
  gates: (taskId?: string, projectId?: string) => ["gates", projectId ?? "all", taskId ?? "all"] as const,
  agentAccessApprovals: (projectId?: string, taskId?: string) => ["agent-access-approvals", projectId ?? "all", taskId ?? "all"] as const,
  evidence: (taskId?: string, projectId?: string) => ["evidence", projectId ?? "all", taskId ?? "all"] as const,
  decisions: (epicId?: string, projectId?: string) => ["decisions", projectId ?? "all", epicId ?? "all"] as const,
  feedback: (projectId?: string) => ["feedback", projectId ?? "all"] as const,
  attempts: (taskId?: string, projectId?: string) => ["attempts", projectId ?? "all", taskId ?? "all"] as const,
  tasks: (projectId?: string) => ["tasks", projectId ?? "all"] as const,
  workMeasurement: (id: string, projectId: string, offset = 0) => ["task", projectId, id, "work-measurement", offset] as const,
  task: (id: string, projectId?: string) => ["task", projectId ?? "all", id] as const,
  docs: (projectId?: string) => ["docs", projectId ?? "all"] as const,
  doc: (path: string, projectId?: string) => ["doc", projectId ?? "all", path] as const,
  docgraph: (projectId?: string) => ["docgraph", projectId ?? "all"] as const,
  docgraphDoc: (projectId: string, subject: string) => ["docgraph", "doc", projectId, subject] as const,
  waveReview: (projectId: string | undefined, waveId: string) => ["wave-review", projectId ?? "all", waveId] as const,
  projectAutomationScope: (projectId: string) => ["project-automation-scope", projectId] as const,
  executions: (projectId: string, params: Record<string, string | undefined>) => ["executions", projectId, params] as const,
  executionInbox: (projectId: string) => ["executions", "inbox", projectId] as const,
  processes: (projectId: string) => ["processes", projectId] as const,
  executionTimeline: (projectId: string, execution: string, params: Record<string, string | undefined>) => ["executions", "timeline", projectId, execution, params] as const,
};

export const useExecutions = (projectId: string, params: Record<string, string | undefined>) =>
  useQuery<ExecutionGraph>({ queryKey: qk.executions(projectId, params), queryFn: () => api.executions(params, projectId), refetchInterval: useLiveRefetchInterval() });
export const useProcesses = (projectId: string) =>
  useQuery<ProcessList>({ queryKey: qk.processes(projectId), queryFn: () => api.processes(projectId), refetchInterval: useLiveRefetchInterval() });
export const useProcessStop = (projectId: string) => { const qc = useQueryClient(); return useMutation({ mutationFn: (id: number) => api.processStop(id, projectId), onSettled: () => void qc.invalidateQueries({ queryKey: ["processes"] }) }); };
export const useExecutionInbox = (projectId: string) =>
  useQuery<ExecutionInbox>({ queryKey: qk.executionInbox(projectId), queryFn: () => api.executionInbox(projectId), refetchInterval: useLiveRefetchInterval() });
export const useExecutionTimeline = (projectId: string, execution: string, params: Record<string, string | undefined>) =>
  useQuery<ExecutionTimeline>({ enabled: !!execution, queryKey: qk.executionTimeline(projectId, execution, params), queryFn: () => api.executionTimeline(execution, params, projectId), refetchInterval: useLiveRefetchInterval() });
export const useExecutionBindingPreview = (projectId: string, execution: string, taskId: string) =>
  useQuery<ExecutionBindingPreview>({ enabled: !!execution && !!taskId, queryKey: ["executions", "binding-preview", projectId, execution, taskId], queryFn: () => api.executionBindingPreview(execution, taskId, projectId) });
export const useExecutionRename = (projectId: string) => { const qc = useQueryClient(); return useMutation({ mutationFn: ({ execution, name }: { execution: string; name: string }) => api.executionRename(execution, name, projectId).then(requireAccepted), onSettled: () => void qc.invalidateQueries({ queryKey: ["executions"] }) }); };
export const useExecutionBind = (projectId: string) => { const qc = useQueryClient(); return useMutation({ mutationFn: ({ execution, taskId }: { execution: string; taskId: string }) => api.executionBind(execution, taskId, projectId).then(requireAccepted), onSettled: () => void qc.invalidateQueries({ queryKey: ["executions"] }) }); };

export const useDaemon = () =>
  useQuery({ queryKey: qk.daemon, queryFn: api.daemon, refetchInterval: useLiveRefetchInterval() });

export const useServeCapabilities = () =>
  useQuery({ queryKey: ["serve-capabilities"], queryFn: api.capabilities, staleTime: 5 * 60_000 });

export const useProjects = () =>
  useQuery({ queryKey: qk.projects, queryFn: api.projects, refetchInterval: useLiveRefetchInterval() });

export const useFactoryOperations = (projectId?: string) =>
  useQuery({
    queryKey: qk.factoryOperations(projectId),
    queryFn: () => api.factoryOperations(projectId),
    refetchInterval: useLiveRefetchInterval(),
  });

export const useRegisterProject = () => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { repoRoot: string; vaultRoot?: string }) => api.registerProject(body).then(requireAccepted),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.projects });
      void qc.invalidateQueries({ queryKey: qk.daemon });
    },
  });
};

export const useProjectRebind = (projectId: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { repoRoot: string; vaultRoot?: string; allowDirty?: boolean; confirm?: string; dryRun?: boolean }) =>
      api.rebindProject(projectId, body).then(requireAccepted),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.projects });
      void qc.invalidateQueries({ queryKey: qk.daemon });
      void qc.invalidateQueries({ predicate: (query) => query.queryKey.some((part) => part === projectId) });
    },
  });
};

export function applyProjectAutomationReadback(projects: ProjectSummary[] | undefined, projectId: string, automationEnabled: boolean, automationSource?: string) {
  return projects?.map((project) => ({
    ...project,
    ...(project.id === projectId ? { automationEnabled, automationSource } : {}),
    checkouts: project.checkouts?.map((checkout) => checkout.id === projectId
      ? { ...checkout, automationEnabled, automationSource }
      : checkout),
  }));
}

export const useProjectAutomationScope = (projectId: string, enabled = true) =>
  useQuery({
    queryKey: qk.projectAutomationScope(projectId),
    queryFn: () => api.projectAutomationScope(projectId),
    enabled: enabled && projectId.length > 0,
    refetchInterval: useLiveRefetchInterval(),
  });

/**
 * After a Background-work toggle settles — success, refusal, or failure —
 * refresh the task, wave, run, attempt, proof, and needs caches from
 * authoritative readback before presenting settled state, even when the
 * stream is disconnected. The toggle response itself carries the persisted
 * scope and audit evidence; invalidation only schedules the re-read, so a
 * failed toggle can never present false success.
 */
export async function invalidateAutomationToggleQueries(
  qc: Pick<ReturnType<typeof useQueryClient>, "invalidateQueries">,
  projectId: string,
): Promise<void> {
  await Promise.all([
    qc.invalidateQueries({ queryKey: qk.projects }),
    qc.invalidateQueries({ queryKey: qk.daemon }),
    qc.invalidateQueries({ queryKey: ["runs"] }),
    qc.invalidateQueries({ queryKey: ["run"] }),
    qc.invalidateQueries({ queryKey: ["tasks"] }),
    qc.invalidateQueries({ queryKey: ["task"] }),
    qc.invalidateQueries({ queryKey: ["waves"] }),
    qc.invalidateQueries({ queryKey: ["wave"] }),
    qc.invalidateQueries({ queryKey: ["wave-list"] }),
    qc.invalidateQueries({ queryKey: ["wave-review"] }),
    qc.invalidateQueries({ queryKey: qk.attempts(undefined, projectId) }),
    qc.invalidateQueries({ queryKey: qk.evidence(undefined, projectId) }),
    qc.invalidateQueries({ queryKey: ["needs"] }),
    qc.invalidateQueries({ queryKey: qk.projectAutomationScope(projectId) }),
  ]);
}

export const useProjectAutomation = (projectId: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (enabled: boolean) => api.setProjectAutomation(projectId, enabled).then(requireAccepted),
    onSuccess: (result) => {
      const automationEnabled = result.automationEnabled;
      if (automationEnabled === undefined) return;
      qc.setQueryData<ProjectSummary[]>(qk.projects, (projects) => applyProjectAutomationReadback(projects, projectId, automationEnabled, result.automationSource));
    },
    onSettled: () => void invalidateAutomationToggleQueries(qc, projectId),
  });
};

export const useProjectVisibility = () => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ projectId, visible }: { projectId: string; visible: boolean }) => api.setProjectVisibility(projectId, visible).then(requireAccepted),
    onMutate: async ({ projectId, visible }) => {
      await qc.cancelQueries({ queryKey: qk.projects });
      const previous = qc.getQueryData<ProjectSummary[]>(qk.projects);
      qc.setQueryData<ProjectSummary[]>(qk.projects, (projects) => projects?.map((project) => project.id === projectId ? { ...project, visible } : project));
      return previous;
    },
    onError: (_error, _variables, previous) => qc.setQueryData(qk.projects, previous),
  });
};

export const useProjectSettings = (projectId: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { workspaceMode?: string; maxActiveRunsPerProject?: number; key?: string; value?: unknown }) =>
      api.setProjectSettings(projectId, body).then(requireAccepted),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.projects });
      void qc.invalidateQueries({ queryKey: ["config"] });
    },
  });
};

export const useConfigResolve = (key: string, projectId?: string) =>
  useQuery({ queryKey: qk.config(key, projectId), queryFn: () => api.configResolve(key, projectId) });

export const useRemoveProject = (projectId: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.removeProject(projectId).then(requireAccepted),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.projects });
      void qc.invalidateQueries({ queryKey: qk.daemon });
    },
  });
};

export const useSetupDoctor = (projectId: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ apply }: { apply: boolean }) => api.setupDoctor(projectId, apply).then(requireAccepted),
    // A repair rewrites local pointers/config; re-resolve anything derived.
    onSettled: (_data, _error, variables) => {
      if (variables?.apply) {
        void qc.invalidateQueries({ queryKey: qk.projects });
        void qc.invalidateQueries({ queryKey: ["config"] });
      }
    },
  });
};

export const useProjectRefresh = (projectId: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.refreshProject(projectId).then(requireAccepted),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.projects });
      void qc.invalidateQueries({ queryKey: qk.docs(projectId) });
      void qc.invalidateQueries({ queryKey: ["doc", projectId] });
      void qc.invalidateQueries({ queryKey: qk.docgraph(projectId) });
      void qc.invalidateQueries({ queryKey: ["docgraph", "doc", projectId] });
    },
  });
};

export const useNeeds = (projectId?: string, enabled = true) =>
  useQuery({
    queryKey: qk.needs(projectId),
    queryFn: () => api.needs(projectId),
    enabled,
    refetchInterval: useLiveRefetchInterval(),
  });

export const useRuns = (projectId?: string, enabled = true) =>
  useQuery({
    queryKey: qk.runs(projectId),
    queryFn: () => api.runs(projectId),
    enabled,
    refetchInterval: useLiveRefetchInterval(),
  });

export const useReviewBatch = (projectId?: string, enabled = true) =>
  useQuery({ queryKey: qk.reviewBatch(projectId), queryFn: () => api.reviewBatch(projectId), enabled, refetchInterval: useLiveRefetchInterval() });

export function interruptedRunReadbackComplete(run: RunDetail | undefined): boolean {
  return run?.leaseStateRaw === "interrupted" && run.processRunning === false;
}

export function runRefetchInterval(
  refreshUntilInterrupted: boolean,
  run: RunDetail | undefined,
  hasQueryError: boolean,
  fallbackInterval: number | false,
  refreshUntilControl = false,
): number | false {
  if (hasQueryError || !isLiveViewVisible() || fallbackInterval === false) return false;
  if (refreshUntilInterrupted && !interruptedRunReadbackComplete(run)) return 2_000;
  // A legacy server may not expose a controls projection. The action caller
  // still needs canonical polling until its readback settles; a server that
  // does expose a pending projection must keep polling after a page reload.
  if (refreshUntilControl || run?.controls?.pending) return 2_000;
  return fallbackInterval;
}

export const useRun = (taskId: string, refreshUntilInterrupted = false, projectId?: string, refreshUntilControl = false) => {
  const refetchInterval = useLiveRefetchInterval();
  return useQuery({
    queryKey: qk.run(taskId, projectId),
    queryFn: () => api.run(taskId, projectId),
    refetchInterval: (query) =>
      runRefetchInterval(
        refreshUntilInterrupted,
        query.state.data,
        query.state.error !== null,
        refetchInterval,
        refreshUntilControl,
      ),
  });
};

export const useAttempt = (attemptId: string | undefined, projectId?: string) =>
  useQuery({
    queryKey: ["attempt", projectId ?? "all", attemptId ?? "none"],
    queryFn: () => api.attempt(attemptId!, projectId),
    enabled: Boolean(attemptId),
    refetchInterval: useLiveRefetchInterval(),
  });

/** A control mutation never updates the run optimistically; readback owns the truth. */
export const useRunAction = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation<RunActionResult, unknown, RunAction>({
    mutationKey: ["run-action", projectId ?? "all", taskId],
    mutationFn: (action) => api.runAction(taskId, action, projectId),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.run(taskId, projectId) });
      void qc.invalidateQueries({ queryKey: qk.runs(projectId) });
      void qc.invalidateQueries({ queryKey: qk.attempts(taskId, projectId) });
      void qc.invalidateQueries({ queryKey: qk.tasks(projectId) });
    },
  });
};

export const useEpics = (projectId?: string) =>
  useQuery({ queryKey: qk.epics(projectId), queryFn: () => api.epics(projectId), refetchInterval: useLiveRefetchInterval() });

export const useWaves = (projectId?: string) =>
  useQuery({ queryKey: qk.waves(projectId), queryFn: () => api.waves(projectId), refetchInterval: useLiveRefetchInterval() });

export const useWaveList = (projectId: string) =>
  useQuery({ queryKey: qk.waveList(projectId), queryFn: () => api.waveList(projectId), refetchInterval: useLiveRefetchInterval() });

// The Now reads sit under the "tasks" key so every task, wave and run refresh
// the stream announces (including a claim or a done) invalidates them.
export const useNow = (projectId: string) =>
  useQuery({ queryKey: ["tasks", projectId, "now"], queryFn: () => api.now(projectId), refetchInterval: useLiveRefetchInterval() });

export const useNowUnit = (projectId: string, unitId: string) =>
  useQuery({ queryKey: ["tasks", projectId, "now", unitId], queryFn: () => api.nowUnit(projectId, unitId), refetchInterval: useLiveRefetchInterval() });

// Archived history is read-only and rarely read: fetch it only once a view asks.
export const useArchived = (projectId: string, enabled = true) =>
  useQuery({ enabled, queryKey: ["tasks", projectId, "archived"], queryFn: () => api.archived(projectId) });

export const useWave = (projectId: string, waveId: string) =>
  useQuery({ queryKey: qk.wave(projectId, waveId), queryFn: () => api.wave(projectId, waveId), refetchInterval: useLiveRefetchInterval() });

export const useGates = (taskId?: string, projectId?: string) =>
  useQuery({ queryKey: qk.gates(taskId, projectId), queryFn: () => api.gates(taskId, projectId), refetchInterval: useLiveRefetchInterval() });

export const useAgentAccessApprovals = (projectId?: string, taskId?: string) =>
  useQuery({ enabled: Boolean(projectId), queryKey: qk.agentAccessApprovals(projectId, taskId), queryFn: () => api.agentAccessApprovals(projectId!, taskId), refetchInterval: useLiveRefetchInterval() });

export const useAgentAccessApprovalAction = (projectId?: string, taskId?: string) => {
  const qc = useQueryClient();
  return useMutation<AgentAccessApprovalResponse, unknown, { requestId: string; expectedRevision: number; decision: "allow_once" | "deny" }>({
    mutationFn: ({ requestId, expectedRevision, decision }) => api.agentAccessApprovalRespond(requestId, expectedRevision, decision, projectId).then(requireAccepted),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: qk.agentAccessApprovals(projectId, taskId) });
      if (taskId) void qc.invalidateQueries({ queryKey: qk.task(taskId, projectId) });
      void qc.invalidateQueries({ queryKey: ["needs"] });
    },
  });
};

export const useEvidence = (taskId?: string, projectId?: string) =>
  useQuery({ queryKey: qk.evidence(taskId, projectId), queryFn: () => api.evidence(taskId, projectId), refetchInterval: useLiveRefetchInterval() });

export const useDecisions = (epicId?: string, projectId?: string) =>
  useQuery({ queryKey: qk.decisions(epicId, projectId), queryFn: () => api.decisions(epicId, projectId), refetchInterval: useLiveRefetchInterval() });

export const useFeedback = (projectId?: string) =>
  useQuery({ queryKey: qk.feedback(projectId), queryFn: () => api.feedback(projectId), refetchInterval: useLiveRefetchInterval() });

export const useAttempts = (taskId?: string, projectId?: string) =>
  useQuery({ queryKey: qk.attempts(taskId, projectId), queryFn: () => api.attempts(taskId, projectId), refetchInterval: useLiveRefetchInterval() });

export const useTasks = (projectId?: string) =>
  useQuery({ queryKey: qk.tasks(projectId), queryFn: () => api.tasks(projectId), refetchInterval: useLiveRefetchInterval() });

export const useTask = (id: string, projectId?: string) =>
  useQuery({ queryKey: qk.task(id, projectId), queryFn: () => api.task(id, projectId), refetchInterval: useLiveRefetchInterval() });

export const useDocList = (projectId?: string) =>
  useQuery({ queryKey: qk.docs(projectId), queryFn: () => api.docs(projectId), refetchInterval: useLiveRefetchInterval() });

export const useDoc = (path: string, projectId?: string) =>
  useQuery({ queryKey: qk.doc(path, projectId), queryFn: () => api.doc(path, projectId), enabled: path.length > 0, refetchInterval: useLiveRefetchInterval() });

export const useDocgraph = (projectId?: string) =>
  useQuery({ queryKey: qk.docgraph(projectId), queryFn: () => api.docgraph(projectId), refetchInterval: useLiveRefetchInterval() });

export const useDocgraphDoc = (projectId: string, subject: string) =>
  useQuery({ queryKey: qk.docgraphDoc(projectId, subject), queryFn: () => api.docgraphDoc(projectId, subject), enabled: subject.length > 0, refetchInterval: useLiveRefetchInterval() });

/**
 * Save an edited corpus document. On success the fresh detail (new rev, links,
 * backlinks, successor) is written straight into the doc cache, and the corpus
 * list + graph query is invalidated so a title/status change is reflected there
 * without a reload. A refused save (conflict/defects) rejects with a typed
 * DocSaveError the reader surfaces inline; nothing is written to the cache.
 */
export const useSaveDocgraphDoc = (projectId: string, subject: string) => {
  const qc = useQueryClient();
  return useMutation<DocgraphSaveResponse, unknown, DocgraphSavePayload>({
    mutationKey: ["docgraph", "save", projectId, subject],
    mutationFn: (payload) => api.saveDocgraphDoc(projectId, subject, payload),
    onSuccess: (data) => {
      // Strip the transient warnings before seeding the read cache — they belong
      // to this save response, not to the persisted document.
      const { warnings: _warnings, ...detail } = data;
      qc.setQueryData<DocgraphDocDetail>(qk.docgraphDoc(projectId, subject), detail);
      void qc.invalidateQueries({ queryKey: qk.docgraph(projectId) });
    },
  });
};

export const waveReviewQuery = (waveId: string, projectId?: string) => ({
  queryKey: qk.waveReview(projectId, waveId),
  queryFn: () => api.waveReview(projectId!, waveId),
  enabled: Boolean(projectId) && Boolean(waveId),
  refetchInterval: liveRefetchInterval,
});

export const useWaveReview = (waveId: string, projectId?: string) =>
  useQuery<WaveReview>({ ...waveReviewQuery(waveId, projectId), refetchInterval: useLiveRefetchInterval() });

export async function invalidateWaveControlQueries(
  qc: Pick<ReturnType<typeof useQueryClient>, "invalidateQueries">,
  projectId: string,
  waveId: string,
): Promise<void> {
  await Promise.all([
    qc.invalidateQueries({ queryKey: qk.waveReview(projectId, waveId) }),
    qc.invalidateQueries({ queryKey: ["waves"] }),
    qc.invalidateQueries({ queryKey: qk.waveList(projectId) }),
    qc.invalidateQueries({ queryKey: qk.wave(projectId, waveId) }),
    qc.invalidateQueries({ queryKey: ["runs"] }),
    qc.invalidateQueries({ queryKey: ["run"] }),
    qc.invalidateQueries({ queryKey: ["tasks"] }),
    qc.invalidateQueries({ queryKey: ["task"] }),
    qc.invalidateQueries({ queryKey: ["needs"] }),
  ]);
}

export const useWaveControl = (projectId: string, waveId: string) => {
  const qc = useQueryClient();
  return useMutation<DirectStartResult, unknown, "start" | "pause" | "resume">({
    mutationFn: (action) => api.waveControl(projectId, waveId, action).then(requireAccepted),
    onSettled: () => void invalidateWaveControlQueries(qc, projectId, waveId),
  });
};

export const useTaskStart = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation<DirectStartResult, unknown, void>({
    mutationFn: () => api.taskStart(projectId!, taskId).then(requireAccepted),
    onSettled: () => {
      invalidateOperatorState(qc, taskId, projectId);
    },
  });
};

/**
 * Redrive (Retry) a run. The mutation resolves with the API's result — a
 * requeue or a refusal reason — which the caller surfaces; on any resolution we
 * refresh the run, the runs list, and the tasks (canonical status may change),
 * so the badge and board never lag behind the action.
 */
export const useRedrive = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationKey: ["redrive", taskId],
    mutationFn: () => api.redrive(taskId, projectId).then(requireAccepted),
    onSettled: () => invalidateRunActionQueries(qc, taskId, projectId),
  });
};

export const useRecovery = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationKey: ["recovery", projectId ?? "all", taskId],
    mutationFn: (action: "retry_review" | "recover_unknown" | "rerun_checks" | "adopt_completed") => api.recover(taskId, action, projectId).then(requireAccepted),
    onSettled: () => invalidateRunActionQueries(qc, taskId, projectId),
  });
};

/**
 * Acknowledge (retire) a settled failed run. Resolves with the API's
 * ActionResult on success; a still-active run is refused as a rejected ApiError
 * the caller surfaces inline. On any resolution the needs, runs, project (sidebar
 * badge), and run-detail queries are invalidated so the acknowledged card stays
 * gone everywhere — including the global "Needs me · all" inbox.
 */
export const useAcknowledgeRun = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationKey: ["acknowledge", taskId],
    mutationFn: () => api.acknowledgeRun(taskId, projectId).then(requireAccepted),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["needs"] });
      void qc.invalidateQueries({ queryKey: ["runs"] });
      void qc.invalidateQueries({ queryKey: ["projects"] });
      void qc.invalidateQueries({ queryKey: qk.run(taskId, projectId) });
    },
  });
};

/**
 * Interrupt a run through the shared CLI transition. The detail read is
 * invalidated immediately; Run Detail then polls until raw lease + verified
 * process state prove the stop instead of trusting the mutation response.
 */
export const useInterrupt = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationKey: ["interrupt", taskId],
    mutationFn: () => api.interrupt(taskId, projectId).then(requireAccepted),
    onSettled: () => invalidateRunActionQueries(qc, taskId, projectId),
  });
};

export async function invalidateRunActionQueries(
  qc: Pick<ReturnType<typeof useQueryClient>, "invalidateQueries">,
  taskId: string,
  projectId?: string,
): Promise<void> {
  await Promise.all([
    qc.invalidateQueries({ queryKey: qk.run(taskId, projectId) }),
    qc.invalidateQueries({ queryKey: ["runs"] }),
    qc.invalidateQueries({ queryKey: ["tasks"] }),
  ]);
}

function invalidateOperatorState(qc: ReturnType<typeof useQueryClient>, taskId?: string, projectId?: string) {
  void qc.invalidateQueries({ queryKey: ["projects"] });
  void qc.invalidateQueries({ queryKey: ["needs"] });
  void qc.invalidateQueries({ queryKey: ["tasks"] });
  void qc.invalidateQueries({ queryKey: ["review", "batch"] });
  void qc.invalidateQueries({ queryKey: ["runs"] });
  void qc.invalidateQueries({ queryKey: ["waves"] });
  void qc.invalidateQueries({ queryKey: projectId ? qk.waveList(projectId) : ["wave-list"] });
  void qc.invalidateQueries({ queryKey: projectId ? ["wave", projectId] : ["wave"] });
  void qc.invalidateQueries({ queryKey: ["gates"] });
  void qc.invalidateQueries({ queryKey: ["evidence"] });
  void qc.invalidateQueries({ queryKey: ["decisions"] });
  void qc.invalidateQueries({ queryKey: ["feedback"] });
  void qc.invalidateQueries({ queryKey: projectId ? ["wave-review", projectId] : ["wave-review"] });
  void qc.invalidateQueries({ queryKey: qk.daemon });
  if (taskId) {
    void qc.invalidateQueries({ queryKey: qk.task(taskId, projectId) });
    void qc.invalidateQueries({ queryKey: qk.run(taskId, projectId) });
    void qc.invalidateQueries({ queryKey: qk.attempts(taskId, projectId) });
  }
}

export const useTaskStatusAction = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { status: string; reason?: string; actor?: string; force?: boolean }) => api.taskStatus(taskId, body, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, taskId, projectId),
  });
};

export const useTaskRoute = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { revision: string; workLevel?: string | null; reviewLevel?: string | null; reviewReason?: string | null; executeProfile?: string | null; reviewProfile?: string | null }) => api.taskRoute(taskId, body, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, taskId, projectId),
  });
};

export const useTaskEdit = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: TaskEditBody) => api.editTask(taskId, body, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, taskId, projectId),
  });
};

export const useTaskCreate = (projectId: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: TaskCreateBody) => api.createTask(body, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, undefined, projectId),
  });
};

export const useDiscardTask = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { dryRun?: boolean; reason?: string; actor?: string; dependents?: "detach" | "discard" }) =>
      api.discardTask(taskId, body, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, taskId, projectId),
  });
};

export const useCloseTask = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { reason?: string; actor?: string; force?: boolean }) => api.closeTask(taskId, body, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, taskId, projectId),
  });
};

export const useLandTask = (taskId: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body?: { branch?: string; from?: string }) => api.landTask(taskId, body ?? {}, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, taskId, projectId),
  });
};

export const useGateAction = () => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { gateId: string; action: "satisfy" | "waive" | "obsolete"; body: { reason?: string; evidence?: string; evidenceRefs?: string[]; actor?: string; force?: boolean; materialRevision?: string }; taskId?: string; projectId?: string }) =>
      api.gateAction(input.gateId, input.action, input.body, input.projectId).then(requireAccepted),
    onSettled: (_data, _err, input) => invalidateOperatorState(qc, input?.taskId, input?.projectId),
  });
};

export const useEvidenceAdd = (taskId?: string, projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Record<string, unknown>) => api.addEvidence(taskId ? { ...body, taskId } : body, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, taskId, projectId),
  });
};

export const useFeedbackAdd = (projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Record<string, unknown>) => api.addFeedback(body, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, undefined, projectId),
  });
};

export const useLandWave = (projectId?: string) => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (waveId: string) => api.landWave(waveId, projectId).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc, undefined, projectId),
  });
};

export const useDaemonAction = () => {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: { action: "start" | "stop" | "resume" | "limits"; body?: Record<string, unknown> }) => api.daemonAction(input.action, input.body ?? {}).then(requireAccepted),
    onSettled: () => invalidateOperatorState(qc),
  });
};

// Keys include both identities and page; never retain another task's evidence.
export const useWorkMeasurement = (taskId: string, projectId: string, offset = 0) =>
 useQuery({ queryKey: qk.workMeasurement(taskId, projectId, offset), queryFn: () => api.workMeasurement(taskId, projectId, offset), enabled: !!taskId && !!projectId, refetchInterval: useLiveRefetchInterval() });

export const useImprovements = (projectId: string) =>
  useQuery({ queryKey: [...qk.feedback(projectId), "improvements"], queryFn: () => api.improvements(projectId), refetchInterval: useLiveRefetchInterval() });
export const useImprovementUpdate = (projectId: string) => {
 const qc = useQueryClient();
 return useMutation({
  mutationFn: (proposal: import("@/types/domain").FeedbackImprovement) => api.updateImprovement(proposal, projectId).then(requireAccepted),
  onSettled: () => invalidateOperatorState(qc, undefined, projectId),
 });
};
