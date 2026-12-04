package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func isACPRunner(runner RunnerName) bool {
	return runner == RunnerACP || runner == RunnerCodexACP || runner == RunnerDevin
}

type runnerWrapperRequest struct {
	Runner          string         `json:"runner"`
	Start           StartRequest   `json:"start"`
	Resume          *ResumeRequest `json:"resume,omitempty"`
	ContainmentPGID int            `json:"-"`
}

func startDetachedRunnerWrapper(ctx context.Context, runner RunnerName, req StartRequest, resume *ResumeRequest, capabilities RunnerCapabilities) (*StartResult, error) {
	_ = ctx
	requestPath := req.StatusPath + ".wrapper-request.json"
	if err := writeRunnerWrapperRequest(requestPath, runnerWrapperRequest{Runner: string(runner), Start: req, Resume: resume}); err != nil {
		return nil, err
	}
	exe, err := runnerWrapperExecutable()
	if err != nil {
		return nil, err
	}
	wrapperLogPath := runnerWrapperLogPath(req)
	cmd := exec.Command(exe, "runner-wrapper", "--request", requestPath)
	if cwd, err := runnerWorkspaceCWD(runner, req.WorkspacePath); err == nil {
		cmd.Dir = cwd
	}
	cmd.Env = os.Environ()
	if stateRoot := strings.TrimSpace(DefaultStateRoot()); stateRoot != "" {
		cmd.Env = append(cmd.Env, "TUSKER_STATE_ROOT="+stateRoot)
	}
	closeStdin := attachDevNullStdin(cmd)
	defer closeStdin()
	if file, err := openSecureScratchAppendUnlocked(req.VaultPath, wrapperLogPath); err == nil {
		defer file.Close()
		cmd.Stdout = file
		cmd.Stderr = file
	} else {
		return nil, fmt.Errorf("open detached runner wrapper log: %w", err)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := cmd.Process.Pid
	pgid := processGroupID(pid)
	processStartedAt := recordedProcessStartTime(pid, time.Now().UTC().Format(time.RFC3339))
	if err := NewEventLog(req.EventSinkPath).Append("attempt_wrapper_spawned", req.AttemptID, runner, map[string]any{
		"pid":           pid,
		"pgid":          pgid,
		"process_start": processStartedAt,
		"request_path":  requestPath,
		"log_path":      wrapperLogPath,
		"status_path":   req.StatusPath,
	}); err != nil {
		if pgid > 0 {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		} else {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		return nil, fmt.Errorf("record detached runner wrapper spawn: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return &StartResult{
		SessionRef:   firstNonEmpty(req.NativeSessionID, resumeSessionRef(resume)),
		StartedAt:    processStartedAt,
		PID:          pid,
		PGID:         pgid,
		ProcessStart: processStartedAt,
		StatusPath:   req.StatusPath,
		Capabilities: capabilities,
		Completed:    false,
		Outcome:      AttemptOutcomeNone,
	}, nil
}

func runnerWrapperLogPath(req StartRequest) string {
	if strings.TrimSpace(req.VaultPath) != "" && strings.TrimSpace(req.ItemID) != "" {
		return filepath.Join(req.VaultPath, "scratch", req.ItemID, "runner-wrapper.log")
	}
	return req.RawLogPath + ".wrapper.log"
}

func runnerWrapperCmd(args Args) error {
	requestPath, err := requireArg(args, "request")
	if err != nil {
		return err
	}
	req, err := readRunnerWrapperRequest(requestPath)
	if err != nil {
		return err
	}
	if err := removePrivateFile(requestPath); err != nil {
		return fmt.Errorf("remove consumed wrapper request: %w", err)
	}
	pid := os.Getpid()
	pgid := processGroupID(pid)
	processStartedAt := recordedProcessStartTime(pid, time.Now().UTC().Format(time.RFC3339))
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		_ = writeRunnerStatusFile(req.Start.StatusPath, 1)
		return fmt.Errorf("open runtime store for wrapper registration: %w", err)
	}
	registered, registerErr := store.registerRunnerWrapperSpawn(req.Start, pid, pgid, processStartedAt)
	if registerErr == nil && registered {
		_, registerErr = store.recordOwnedProcess(req.Start.AttemptID, processKindAgentSession, pid, pgid, processStartedAt, processStarterFor(os.Getppid()))
	}
	closeErr := store.Close()
	if registerErr != nil {
		_ = writeRunnerStatusFile(req.Start.StatusPath, 1)
		return fmt.Errorf("register runner wrapper spawn: %w", registerErr)
	}
	if closeErr != nil {
		_ = writeRunnerStatusFile(req.Start.StatusPath, 1)
		return fmt.Errorf("close wrapper runtime store: %w", closeErr)
	}
	if !registered {
		_ = writeRunnerStatusFile(req.Start.StatusPath, 130)
		return tuskerError(errorInvalidTransition, "wrapper lease was recovered or revoked before spawn")
	}
	if err := NewEventLog(req.Start.EventSinkPath).Append("attempt_wrapper_spawned", req.Start.AttemptID, RunnerName(req.Runner), map[string]any{
		"pid": pid, "pgid": pgid, "process_start": processStartedAt, "request_path": requestPath,
		"log_path": runnerWrapperLogPath(req.Start), "status_path": req.Start.StatusPath,
	}); err != nil {
		_ = writeRunnerStatusFile(req.Start.StatusPath, 1)
		return fmt.Errorf("register runner wrapper identity: %w", err)
	}
	req.ContainmentPGID = pgid
	return runRunnerWrapper(context.Background(), req)
}

func runnerWrapperExecutable() (string, error) {
	if exe := strings.TrimSpace(os.Getenv("TUSKER_WRAPPER_EXE")); exe != "" {
		return exe, nil
	}
	return os.Executable()
}

func runRunnerWrapper(parent context.Context, req runnerWrapperRequest) error {
	return runRunnerWrapperWithChildStarter(parent, req, runnerWrapperStartChild)
}

func runRunnerWrapperWithChildStarter(
	parent context.Context,
	req runnerWrapperRequest,
	startChild func(context.Context, runnerWrapperRequest) (*StartResult, error),
) error {
	ctx, stopSignals := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	stopHeartbeat := make(chan string, 1)
	heartbeatCtx, cancelHeartbeat := context.WithCancel(ctx)
	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		runnerWrapperHeartbeat(heartbeatCtx, req.Start, stopHeartbeat)
	}()
	// Wait for the heartbeat to close its runtime store, so nothing writes to
	// the state root after the wrapper returns.
	defer func() {
		cancelHeartbeat()
		<-heartbeatDone
	}()

	childCtx, cancelChild := context.WithCancel(ctx)
	defer cancelChild()
	result, err := startChild(childCtx, req)
	if err != nil {
		if ctx.Err() != nil {
			_ = appendRawLogLine(runnerWrapperDiagnosticPath(req.Start), "runner wrapper stopping: "+ctx.Err().Error())
			runnerWrapperPublishStatusIfAbsent(
				req.Start,
				130,
				AttemptOutcomeInterrupted,
				"runner wrapper cancelled before child terminal status",
			)
			runnerWrapperReapACPContainmentAfterStatus(req)
			return nil
		}
		// A typed config error (for example an unknown model) keeps its reason
		// code, so the run shows config_invalid instead of an unclassified failure.
		if wrote, _ := writeRunnerStatusFileIfAbsentWithOutcome(req.Start.StatusPath, 1, AttemptOutcomeFailed, "runner wrapper could not start child: "+err.Error(), 0, runnerWrapperStartFailureCode(err)); wrote {
			notifyDaemonRunStatus(req.Start)
		}
		runnerWrapperReapACPContainmentAfterStatus(req)
		return err
	}
	if RunnerName(req.Runner) == RunnerClaude {
		if handle, ok := liveRegistry.Find(req.Start.AttemptID).(*claudeLiveHandle); ok {
			stopControl, controlErr := serveClaudeWrapperControl(childCtx, req.Start, handle)
			if controlErr != nil {
				_ = appendRawLogLine(runnerWrapperDiagnosticPath(req.Start), "Claude control channel unavailable: "+controlErr.Error())
			} else {
				defer stopControl()
			}
		}
	}
	return runnerWrapperWait(ctx, cancelChild, req, result, stopHeartbeat)
}

func runnerWrapperStartChild(ctx context.Context, req runnerWrapperRequest) (*StartResult, error) {
	runner := RunnerName(strings.TrimSpace(req.Runner))
	// The wrapper's recorded session/PGID is the durable containment boundary.
	// Its child must stay inside that group so a hard group kill cannot orphan a
	// worker that later races a reclaimed attempt in the same workspace.
	req.Start.ContainmentPGID = req.ContainmentPGID
	switch runner {
	case RunnerClaude:
		return startLiveClaude(ctx, req.Start, req.Resume)
	case RunnerCodexAppServer:
		if req.Resume != nil {
			return startLiveCodex(ctx, req.Start, req.Resume)
		}
		return startLiveCodex(ctx, req.Start, nil)
	case RunnerCodexExec:
		execReq := runnerExecRequest{
			ProjectID: req.Start.ProjectID, RecordID: req.Start.RecordID, ItemID: req.Start.ItemID, AttemptID: req.Start.AttemptID,
			Lane: req.Start.Lane, WorkRevision: req.Start.WorkRevision, LeaseGeneration: req.Start.LeaseGeneration, WorkingDir: req.Start.WorkingDir, WorkspacePath: req.Start.WorkspacePath,
			RepoRoot: req.Start.RepoRoot, PromptPath: req.Start.PromptPath, EventSinkPath: req.Start.EventSinkPath, RawLogPath: req.Start.RawLogPath, StatusPath: req.Start.StatusPath,
			RawLogMaxBytes:   req.Start.RawLogMaxBytes,
			RunnerPathPrefix: req.Start.RunnerPathPrefix,
			Command:          req.Start.Command, CommandArgv: append([]string(nil), req.Start.CommandArgv...), CommandExecutableFP: req.Start.CommandExecutableFP, CommandSearchPath: req.Start.CommandSearchPath,
			RunnerProfile: req.Start.RunnerProfile, RunnerHarness: req.Start.RunnerHarness, RunnerModel: req.Start.RunnerModel, RunnerEffort: req.Start.RunnerEffort,
			Actor:    req.Start.Actor,
			NotePath: req.Start.NotePath, VaultPath: req.Start.VaultPath, CodexPolicy: req.Start.CodexPolicy, ExternalLoop: req.Start.ExternalLoop,
			ContainmentPGID: req.ContainmentPGID,
		}
		if req.Resume != nil {
			execReq.SessionRef = req.Resume.SessionRef
			execReq.MessageRef = req.Resume.MessageRef
			execReq.Command = firstNonEmpty(req.Resume.Command, req.Start.Command)
			execReq.ResumeMode = true
		}
		return executeRunnerCommand(ctx, runner, execReq, RunnerCapabilities{StructuredEvents: true, ResumeSession: true, MachineFinalStatus: true, UsageMetrics: true})
	case RunnerMuse:
		execReq := runnerExecRequest{
			ProjectID: req.Start.ProjectID, RecordID: req.Start.RecordID, ItemID: req.Start.ItemID, AttemptID: req.Start.AttemptID,
			Lane: req.Start.Lane, WorkRevision: req.Start.WorkRevision, LeaseGeneration: req.Start.LeaseGeneration, WorkingDir: req.Start.WorkingDir, WorkspacePath: req.Start.WorkspacePath,
			RepoRoot: req.Start.RepoRoot, PromptPath: req.Start.PromptPath, EventSinkPath: req.Start.EventSinkPath, RawLogPath: req.Start.RawLogPath, StatusPath: req.Start.StatusPath,
			RawLogMaxBytes: req.Start.RawLogMaxBytes, RunnerPathPrefix: req.Start.RunnerPathPrefix,
			Command: req.Start.Command, CommandArgv: append([]string(nil), req.Start.CommandArgv...), CommandExecutableFP: req.Start.CommandExecutableFP, CommandSearchPath: req.Start.CommandSearchPath,
			RunnerProfile: req.Start.RunnerProfile, RunnerHarness: req.Start.RunnerHarness, RunnerModel: req.Start.RunnerModel, RunnerEffort: req.Start.RunnerEffort,
			Actor: req.Start.Actor, NotePath: req.Start.NotePath, VaultPath: req.Start.VaultPath, CodexPolicy: req.Start.CodexPolicy,
			ExternalLoop: req.Start.ExternalLoop, ContainmentPGID: req.ContainmentPGID,
		}
		if req.Resume != nil {
			execReq.SessionRef = req.Resume.SessionRef
			execReq.MessageRef = req.Resume.MessageRef
			execReq.Command = firstNonEmpty(req.Resume.Command, req.Start.Command)
			execReq.ResumeMode = true
		}
		return executeRunnerCommand(ctx, runner, execReq, RunnerCapabilities{StructuredEvents: true, ResumeSession: true, MachineFinalStatus: true, UsageMetrics: true})
	case RunnerACP, RunnerDevin:
		if req.Resume != nil {
			if runner != RunnerDevin {
				return nil, tuskerError(errorInvalidTransition, "generic ACP wrapper cannot resume a provider session")
			}
			return startLiveACPForRunnerWithSession(ctx, req.Start, runner, req.Resume.SessionRef)
		}
		return startLiveACPForRunner(ctx, req.Start, runner)
	case RunnerCodexACP:
		if err := validateCodexACPWrapperRequest(req); err != nil {
			return nil, err
		}
		return startLiveACPForRunner(ctx, req.Start, runner)
	default:
		return nil, tuskerError(errorConfigInvalid, "runner wrapper does not support runner "+string(runner))
	}
}

func runnerWrapperWait(ctx context.Context, cancelChild context.CancelFunc, req runnerWrapperRequest, result *StartResult, stopHeartbeat <-chan string) error {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var childGoneSince time.Time
	for {
		if fileExists(req.Start.StatusPath) {
			runnerWrapperRecordDirectOutcome(req.Start)
			runnerWrapperReapACPContainmentAfterStatus(req)
			return nil
		}
		// Live adapters own their child wait. If that child has already been reaped
		// without publishing a terminal status, do not leave this wrapper's
		// heartbeat renewing the lease forever. Publish one bounded failure and
		// let the daemon's normal retry/park policy classify it.
		// The handle closes the child and then drains the final updates
		// before it publishes the terminal status, so a reaped child without a
		// status is only a failure once that drain has had time to finish.
		if acpChildExitedWithoutStatus(result, req.Start.StatusPath) && childGoneFor(&childGoneSince) >= acpTerminalStatusGrace {
			cancelChild()
			runner := RunnerName(strings.TrimSpace(req.Runner))
			reason := string(runner) + " child exited without terminal status"
			if isACPRunner(runner) {
				reason = "acp_v1 child exited without terminal status"
			}
			runnerWrapperPublishStatusIfAbsent(req.Start, 1, AttemptOutcomeFailed, reason)
			runnerWrapperRecordDirectOutcome(req.Start)
			runnerWrapperReapACPContainmentAfterStatus(req)
			return nil
		}
		select {
		case reason := <-stopHeartbeat:
			cancelChild()
			runnerWrapperInterrupt(req, result, reason)
			err := runnerWrapperWaitForStatus(req.Start, runnerWrapperStopTimeout())
			runnerWrapperRecordDirectOutcome(req.Start)
			runnerWrapperReapACPContainmentAfterStatus(req)
			return err
		case <-ctx.Done():
			cancelChild()
			runnerWrapperInterrupt(req, result, ctx.Err().Error())
			err := runnerWrapperWaitForStatus(req.Start, runnerWrapperStopTimeout())
			runnerWrapperRecordDirectOutcome(req.Start)
			runnerWrapperReapACPContainmentAfterStatus(req)
			return err
		case <-ticker.C:
		}
	}
}

// acpTerminalStatusGrace is how long the wrapper waits for the ACP handle's
// own terminal status after the child is gone.
var acpTerminalStatusGrace = 10 * time.Second

func childGoneFor(since *time.Time) time.Duration {
	if since.IsZero() {
		*since = time.Now()
	}
	return time.Since(*since)
}

func acpChildExitedWithoutStatus(result *StartResult, statusPath string) bool {
	if result == nil || result.PID <= 0 || strings.TrimSpace(statusPath) == "" || fileExists(statusPath) {
		return false
	}
	if strings.TrimSpace(result.ProcessStart) != "" {
		return !processIdentityMatches(RunStatus{ProcessPID: result.PID, ProcessPGID: result.PGID, ProcessStartedAt: result.ProcessStart})
	}
	return !processExists(result.PID)
}

// The wrapper is the process-group owner. Once a terminal status is durable,
// kill that group before the wrapper exits so a runner descendant that kept
// stdout/stderr open cannot outlive its attempt. This intentionally includes
// the wrapper itself; terminal status was recorded first and is the durable
// supervisor handoff. Every contained runner takes this path, not only ACP:
// the monitor must never signal the wrapper's own group before publication.
// Unit tests never enter this branch through the wrapper because only the real
// runner-wrapper command supplies a containment PGID equal to its own PID.
func runnerWrapperReapACPContainmentAfterStatus(req runnerWrapperRequest) {
	reapContainedProcessGroup(req.ContainmentPGID, os.Getpid())
}

// reapContainedProcessGroup kills the wrapper-owned group only while the
// caller still leads it. A stale or foreign PGID — including a numerically
// reused one — is refused, so teardown can never signal an unrelated group.
func reapContainedProcessGroup(containmentPGID, selfPID int) bool {
	if containmentPGID <= 0 || selfPID <= 0 || containmentPGID != selfPID || processGroupID(selfPID) != containmentPGID {
		return false
	}
	if err := syscall.Kill(-containmentPGID, syscall.SIGKILL); err != nil {
		return errors.Is(err, syscall.ESRCH)
	}
	return true
}

func runnerWrapperRecordDirectOutcome(req StartRequest) {
	if strings.TrimSpace(req.StatusPath) == "" || !fileExists(req.StatusPath) {
		return
	}
	status, err := readRunnerProcessStatus(req.StatusPath)
	if err != nil {
		return
	}
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		return
	}
	defer store.Close()
	run, err := findRunScopedOrAmbiguous(store, req.ProjectID, req.RecordID)
	if err != nil || run == nil || !runnerWrapperOwnsRun(*run, req) {
		return
	}
	note, err := resolveRunnerExitNote(req)
	if err != nil {
		return
	}
	classification := classifyRunnerProcessExit(*run, status, note, req.VaultPath, req.ActiveStates)
	updateRunAttemptFromRun(store, *run, classification.outcome, classification.exitCode, classification.reason, runnerProcessFinishedAt(status))
}

func runnerWrapperOwnsRun(run RunStatus, req StartRequest) bool {
	if strings.TrimSpace(req.ProjectID) != "" && run.ProjectID != req.ProjectID {
		return false
	}
	if strings.TrimSpace(run.ActiveAttemptID) != "" && run.ActiveAttemptID != req.AttemptID {
		return false
	}
	if strings.TrimSpace(run.LeaseOwner) != "" && run.LeaseOwner != req.AttemptID {
		return false
	}
	if req.LeaseGeneration > 0 && run.LeaseGeneration != req.LeaseGeneration {
		return false
	}
	switch LeaseState(strings.TrimSpace(run.LeaseState)) {
	case LeaseStateClaimed, LeaseStateRunning:
		return true
	default:
		return false
	}
}

func runnerWrapperWaitForStatus(req StartRequest, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fileExists(req.StatusPath) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if req.RawLogMaxBytes > 0 {
		runnerWrapperPublishStatusIfAbsent(req, 130, AttemptOutcomeInterrupted, "runner wrapper timed out waiting for bounded child cleanup")
	} else {
		runnerWrapperPublishStatusIfAbsent(req, 130, AttemptOutcomeInterrupted, "runner wrapper timed out waiting for child cleanup")
	}
	return nil
}

func runnerWrapperStartFailureCode(err error) RunFailureReasonCode {
	var typed *TuskerError
	if errors.As(err, &typed) && typed.Code == errorConfigInvalid {
		return RunFailureConfigInvalid
	}
	return ""
}

func runnerWrapperPublishStatusIfAbsent(req StartRequest, exitCode int, outcome AttemptOutcome, reason string) {
	if wrote, _ := writeRunnerStatusFileIfAbsentWithOutcome(req.StatusPath, exitCode, outcome, reason, 0); wrote {
		notifyDaemonRunStatus(req)
	}
}

func runnerWrapperInterrupt(req runnerWrapperRequest, result *StartResult, reason string) {
	_ = appendRawLogLine(runnerWrapperDiagnosticPath(req.Start), "runner wrapper stopping: "+reason)
	if handle := liveRegistry.Find(req.Start.AttemptID); handle != nil {
		_ = handle.Interrupt(context.Background())
		return
	}
	if result != nil && result.PGID > 0 {
		_ = syscall.Kill(-result.PGID, syscall.SIGINT)
		for i := 0; i < 20 && result.PID > 0 && processExists(result.PID); i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if result.PID > 0 && processExists(result.PID) {
			_ = syscall.Kill(-result.PGID, syscall.SIGTERM)
		}
	}
}

func runnerWrapperDiagnosticPath(req StartRequest) string {
	if req.RawLogMaxBytes > 0 {
		return runnerWrapperLogPath(req)
	}
	return req.RawLogPath
}

func runnerWrapperHeartbeat(ctx context.Context, req StartRequest, stop chan<- string) {
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		nonBlockingWrapperStop(stop, err.Error())
		return
	}
	defer store.Close()
	interval := runnerWrapperHeartbeatInterval()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if decision := runnerWrapperBeat(store, req); !decision.Continue {
			nonBlockingWrapperStop(stop, decision.StopReason)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type runnerWrapperLeaseDecision struct {
	Continue   bool
	StopReason string
}

func runnerWrapperContinue() runnerWrapperLeaseDecision {
	return runnerWrapperLeaseDecision{Continue: true}
}

func runnerWrapperStop(reason string) runnerWrapperLeaseDecision {
	if strings.TrimSpace(reason) == "" {
		reason = "lease stop signal"
	}
	return runnerWrapperLeaseDecision{StopReason: reason}
}

func runnerWrapperBeat(store *RuntimeStore, req StartRequest) runnerWrapperLeaseDecision {
	if store == nil {
		return runnerWrapperStop("lease store unavailable")
	}
	renewed, err := store.RenewRunLease(RuntimeLeaseRenewal{
		ProjectID:      req.ProjectID,
		RecordID:       req.RecordID,
		Owner:          req.AttemptID,
		Generation:     req.LeaseGeneration,
		TTL:            defaultRunLeaseTTL,
		Now:            time.Now().UTC(),
		Dispatchable:   true,
		ProcessPID:     os.Getpid(),
		ProcessPGID:    processGroupID(os.Getpid()),
		ProcessStarted: recordedProcessStartTime(os.Getpid(), time.Now().UTC().Format(time.RFC3339)),
	})
	if err != nil {
		return runnerWrapperStop("lease heartbeat error: " + err.Error())
	}
	if renewed {
		return runnerWrapperContinue()
	}
	return runnerWrapperStopSignal(store, req)
}

func runnerWrapperStopSignal(store *RuntimeStore, req StartRequest) runnerWrapperLeaseDecision {
	run, err := findRunScopedOrAmbiguous(store, req.ProjectID, req.RecordID)
	if err != nil {
		return runnerWrapperStop("lease state unavailable: " + err.Error())
	}
	if run == nil {
		return runnerWrapperStop("lease row missing")
	}
	if run.LeaseGeneration > req.LeaseGeneration {
		return runnerWrapperStop(fmt.Sprintf("lease generation advanced from %d to %d", req.LeaseGeneration, run.LeaseGeneration))
	}
	if run.LeaseGeneration > 0 && run.LeaseGeneration != req.LeaseGeneration {
		return runnerWrapperStop(fmt.Sprintf("lease generation changed from %d to %d", req.LeaseGeneration, run.LeaseGeneration))
	}
	if owner := strings.TrimSpace(run.LeaseOwner); owner != "" && owner != req.AttemptID {
		return runnerWrapperStop("lease owner changed from " + req.AttemptID + " to " + owner)
	}
	switch LeaseState(strings.TrimSpace(run.LeaseState)) {
	case LeaseStateClaimed, LeaseStateRunning:
		return runnerWrapperContinue()
	case "":
		return runnerWrapperStop("lease state cleared")
	default:
		return runnerWrapperStop("lease state changed to " + run.LeaseState)
	}
}

func nonBlockingWrapperStop(stop chan<- string, reason string) {
	select {
	case stop <- reason:
	default:
	}
}

func runnerWrapperHeartbeatInterval() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("TUSKER_WRAPPER_HEARTBEAT_MS")); raw != "" {
		if ms := atoiSafe(raw); ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return defaultRunHeartbeatInterval
}

func runnerWrapperStopTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("TUSKER_WRAPPER_STOP_TIMEOUT_MS")); raw != "" {
		if ms := atoiSafe(raw); ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return 10 * time.Second
}

func waitForWrapperDrain(store *RuntimeStore, timeout time.Duration) (bool, error) {
	if store == nil {
		return true, nil
	}
	deadline := time.Now().UTC().Add(timeout)
	for {
		running := 0
		runs, err := store.ListRuns()
		if err != nil {
			return false, err
		}
		for _, run := range runs {
			if isDispatchingLeaseState(run.LeaseState) && run.ProcessPID > 0 && processIdentityMatches(run) {
				running++
			}
		}
		if running == 0 {
			return true, nil
		}
		if time.Now().UTC().After(deadline) {
			return false, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func writeRunnerWrapperRequest(path string, req runnerWrapperRequest) error {
	raw, err := json.MarshalIndent(req, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFileReplace(path, append(raw, '\n'))
}

func readRunnerWrapperRequest(path string) (runnerWrapperRequest, error) {
	raw, err := readPrivateFile(path, 1<<20)
	if err != nil {
		return runnerWrapperRequest{}, err
	}
	var req runnerWrapperRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return runnerWrapperRequest{}, err
	}
	if strings.TrimSpace(req.Start.AttemptID) == "" {
		return runnerWrapperRequest{}, fmt.Errorf("wrapper request missing attempt id")
	}
	return req, nil
}
