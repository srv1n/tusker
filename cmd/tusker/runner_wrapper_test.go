package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWrapperDetached(t *testing.T) {
	dir := t.TempDir()
	stateRoot := filepath.Join(dir, "state")
	t.Setenv("TUSKER_STATE_ROOT", stateRoot)
	helperPath := filepath.Join(dir, "wrapper-helper.sh")
	helperPIDPath := filepath.Join(dir, "wrapper-helper.pid")
	if err := writeText(helperPath, "#!/bin/sh\n"+"echo \"$$\" > \"$TUSKER_HELPER_PID\"\n"+"echo wrapper-helper-stdout\n"+"echo wrapper-helper-stderr >&2\n"+"sleep 2\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(helperPath, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUSKER_WRAPPER_EXE", helperPath)
	t.Setenv("TUSKER_HELPER_PID", helperPIDPath)

	req, err := runnerWrapperRequestForTest(dir)
	if err != nil {
		t.Fatal(err)
	}
	req.Start.Command = "codex app-server"
	result, err := (&CodexAppServerRunner{}).Start(context.Background(), req.Start)
	if err != nil {
		t.Fatal(err)
	}
	if result.PGID > 0 {
		t.Cleanup(func() { _ = syscall.Kill(-result.PGID, syscall.SIGTERM) })
	}
	helperPID := waitForPIDFile(t, helperPIDPath)
	if helperPID != result.PID {
		t.Fatalf("wrapper result pid should be helper pid: result=%d helper=%d", result.PID, helperPID)
	}
	if result.PGID != result.PID {
		t.Fatalf("detached wrapper should own its process group: pid=%d pgid=%d", result.PID, result.PGID)
	}
	if strings.TrimSpace(result.ProcessStart) == "" {
		t.Fatalf("expected wrapper process start time: %#v", result)
	}
	if !processIdentityMatches(RunStatus{ProcessPID: result.PID, ProcessPGID: result.PGID, ProcessStartedAt: result.ProcessStart}) {
		t.Fatalf("recorded wrapper identity does not match live process: %#v", result)
	}
	waitForFileText(t, runnerWrapperLogPath(req.Start), "wrapper-helper-stdout")
	waitForFileText(t, runnerWrapperLogPath(req.Start), "wrapper-helper-stderr")
	request, err := readRunnerWrapperRequest(req.Start.StatusPath + ".wrapper-request.json")
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, string(RunnerCodexAppServer), request.Runner, "wrapper request runner")
}

func TestRunnerWrapperChildInheritsWrapperProcessGroup(t *testing.T) {
	dir := t.TempDir()
	req, err := runnerWrapperRequestForTest(dir)
	if err != nil {
		t.Fatal(err)
	}
	req.Runner = string(RunnerCodexExec)
	req.Start.Command = "sleep 30"
	req.ContainmentPGID = processGroupID(os.Getpid())
	result, err := runnerWrapperStartChild(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Kill(result.PID, syscall.SIGKILL)
		// The runner goroutine writes the status file after the child exits;
		// let it finish before TempDir cleanup removes the directory.
		waitForStatusFile(t, result.StatusPath)
	}()

	childPGID := processGroupID(result.PID)
	wrapperPGID := processGroupID(os.Getpid())
	if childPGID <= 0 || childPGID != wrapperPGID {
		t.Fatalf("wrapper child escaped containment: child pid=%d pgid=%d wrapper pgid=%d", result.PID, childPGID, wrapperPGID)
	}
}

func TestRunnerWrapperSpawnEventErrorStopsDetachedProcess(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TUSKER_STATE_ROOT", filepath.Join(dir, "state"))
	helperPath := filepath.Join(dir, "wrapper-helper.sh")
	helperPIDPath := filepath.Join(dir, "wrapper-helper.pid")
	if err := writeText(helperPath, "#!/bin/sh\n"+"echo \"$$\" > \"$TUSKER_HELPER_PID\"\n"+"sleep 30\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(helperPath, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUSKER_WRAPPER_EXE", helperPath)
	t.Setenv("TUSKER_HELPER_PID", helperPIDPath)

	req, err := runnerWrapperRequestForTest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(req.Start.EventSinkPath, []byte("{\"seq\":1}"), 0o600); err != nil {
		t.Fatal(err)
	}
	lockFile, err := os.OpenFile(req.Start.EventSinkPath+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	locked := true
	defer func() {
		if locked {
			_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		}
	}()

	type startResponse struct {
		result *StartResult
		err    error
	}
	done := make(chan startResponse, 1)
	go func() {
		result, startErr := startDetachedRunnerWrapper(context.Background(), RunnerCodexExec, req.Start, nil, RunnerCapabilities{})
		done <- startResponse{result: result, err: startErr}
	}()
	pid := waitForPIDFile(t, helperPIDPath)
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	locked = false

	var response startResponse
	select {
	case response = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for detached wrapper event error")
	}
	if response.err == nil || !strings.Contains(response.err.Error(), "partial trailing record") {
		t.Fatalf("expected detached wrapper spawn event error, got result=%#v err=%v", response.result, response.err)
	}
	if response.result != nil {
		t.Fatalf("failed spawn event must not return a live result: %#v", response.result)
	}
	deadline := time.Now().Add(time.Second)
	for processExists(pid) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if processExists(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("wrapper process %d survived failed spawn event", pid)
	}
}

func TestWrapperStopSignal(t *testing.T) {
	store, req := setupRunnerWrapperRuntime(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runRunnerWrapper(ctx, req) }()
	waitForWrapperHeartbeat(t, store, req)
	cancel()
	if err := waitForWrapperDone(t, done); err != nil {
		t.Fatal(err)
	}
	assertRunnerStatusExitCode(t, req.Start.StatusPath, 130)
	waitForFileText(t, req.Start.RawLogPath, "runner wrapper stopping:")
}

func TestWrapperSignalTerminalStatusPrecedence(t *testing.T) {
	t.Run("authoritative child terminal status survives cancelled start", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("TUSKER_STATE_ROOT", filepath.Join(dir, "state"))
		req, err := runnerWrapperRequestForTest(dir)
		if err != nil {
			t.Fatal(err)
		}
		req.Start.RawLogMaxBytes = completionAuthoritativeRawLogMaxBytes
		ctx, cancel := context.WithCancel(context.Background())
		started := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- runRunnerWrapperWithChildStarter(ctx, req, func(childCtx context.Context, _ runnerWrapperRequest) (*StartResult, error) {
				close(started)
				<-childCtx.Done()
				if wrote, writeErr := writeRunnerStatusFileIfAbsentWithOutcome(
					req.Start.StatusPath,
					completionAuthoritativeRawLogOverflowExitCode,
					AttemptOutcomeFailed,
					"completion-authoritative raw log exceeded byte limit",
					0,
				); writeErr != nil || !wrote {
					return nil, fmt.Errorf("publish child terminal status: wrote=%t err=%v", wrote, writeErr)
				}
				return nil, childCtx.Err()
			})
		}()
		<-started
		cancel()
		if err := waitForWrapperDone(t, done); err != nil {
			t.Fatal(err)
		}
		status, err := readRunnerProcessStatus(req.Start.StatusPath)
		if err != nil {
			t.Fatal(err)
		}
		if status.ExitCode != completionAuthoritativeRawLogOverflowExitCode ||
			AttemptOutcome(status.Outcome) != AttemptOutcomeFailed ||
			!strings.Contains(status.Reason, "raw log exceeded") {
			t.Fatalf("wrapper cancellation clobbered child terminal status: %#v", status)
		}
	})

	t.Run("cancelled start publishes 130 only when status is absent", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("TUSKER_STATE_ROOT", filepath.Join(dir, "state"))
		req, err := runnerWrapperRequestForTest(dir)
		if err != nil {
			t.Fatal(err)
		}
		req.Start.RawLogMaxBytes = completionAuthoritativeRawLogMaxBytes
		ctx, cancel := context.WithCancel(context.Background())
		started := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- runRunnerWrapperWithChildStarter(ctx, req, func(childCtx context.Context, _ runnerWrapperRequest) (*StartResult, error) {
				close(started)
				<-childCtx.Done()
				return nil, childCtx.Err()
			})
		}()
		<-started
		cancel()
		if err := waitForWrapperDone(t, done); err != nil {
			t.Fatal(err)
		}
		status, err := readRunnerProcessStatus(req.Start.StatusPath)
		if err != nil {
			t.Fatal(err)
		}
		if status.ExitCode != 130 || AttemptOutcome(status.Outcome) != AttemptOutcomeInterrupted {
			t.Fatalf("wrapper did not publish the missing cancellation terminal status: %#v", status)
		}
	})

	t.Run("real bounded codex exec cancellation publishes one terminal status", func(t *testing.T) {
		store, req := setupRunnerWrapperRuntime(t)
		req.Start.RawLogMaxBytes = 1024
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- runRunnerWrapper(ctx, req) }()
		waitForWrapperHeartbeat(t, store, req)
		cancel()
		if err := waitForWrapperDone(t, done); err != nil {
			t.Fatal(err)
		}
		status, err := readRunnerProcessStatus(req.Start.StatusPath)
		if err != nil {
			t.Fatal(err)
		}
		if status.ExitCode != 130 || AttemptOutcome(status.Outcome) != AttemptOutcomeInterrupted {
			t.Fatalf("bounded CodexExec cancellation did not preserve terminal precedence: %#v", status)
		}
	})
}

func TestWrapperStopSignalDaemonAbsenceContinuesHeartbeat(t *testing.T) {
	store, req := setupRunnerWrapperRuntime(t)
	if err := writeText(req.Start.NotePath, "---\nid: APP-T-0001\nstatus: review\n---\n"); err != nil {
		t.Fatal(err)
	}
	decision := runnerWrapperBeat(store, req.Start)
	if !decision.Continue {
		t.Fatalf("daemon absence/non-dispatchable note must not stop wrapper heartbeat: %#v", decision)
	}
	run, err := store.FindRun(req.Start.RecordID)
	if err != nil {
		t.Fatal(err)
	}
	if run == nil || run.LeaseState != string(LeaseStateRunning) || strings.TrimSpace(run.LastHeartbeatAt) == "" {
		t.Fatalf("wrapper should renew its own lease heartbeat, got %#v", run)
	}
}

func TestWrapperDaemonlessExitClassification(t *testing.T) {
	store, req := setupRunnerWrapperRuntime(t)
	req.Start.Command = "sh -c 'exit 0'"
	done := make(chan error, 1)
	go func() { done <- runRunnerWrapper(context.Background(), req) }()
	if err := waitForWrapperDone(t, done); err != nil {
		t.Fatal(err)
	}
	assertRunnerStatusExitCode(t, req.Start.StatusPath, 0)
	attempts, err := store.ListAttemptsForRun(req.Start.ProjectID, req.Start.RecordID)
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 1 {
		t.Fatalf("expected one direct attempt record, got %#v", attempts)
	}
	assertEqual(t, string(AttemptOutcomeEarlyExit), attempts[0].Outcome, "daemon-less wrapper attempt outcome")
	if attempts[0].Outcome == string(AttemptOutcomeSucceeded) {
		t.Fatalf("daemon-less active-tracker exit must not record succeeded: %#v", attempts[0])
	}
}

func TestWrapperStopSignalOwnerChangeStopsWrapper(t *testing.T) {
	store, req := setupRunnerWrapperRuntime(t)
	run, err := store.FindRun(req.Start.RecordID)
	if err != nil {
		t.Fatal(err)
	}
	run.LeaseOwner = "other-attempt"
	if err := store.UpsertRun(*run); err != nil {
		t.Fatal(err)
	}
	decision := runnerWrapperBeat(store, req.Start)
	if decision.Continue || !strings.Contains(decision.StopReason, "lease owner changed") {
		t.Fatalf("expected owner-change stop signal, got %#v", decision)
	}
}

func TestWrapperStopSignalLeaseStateStopsWrapper(t *testing.T) {
	store, req := setupRunnerWrapperRuntime(t)
	run, err := store.FindRun(req.Start.RecordID)
	if err != nil {
		t.Fatal(err)
	}
	run.LeaseState = string(LeaseStateInterrupted)
	if err := store.UpsertRun(*run); err != nil {
		t.Fatal(err)
	}
	decision := runnerWrapperBeat(store, req.Start)
	if decision.Continue || !strings.Contains(decision.StopReason, "lease state changed to interrupted") {
		t.Fatalf("expected lease-state stop signal, got %#v", decision)
	}
}

func TestWrapperFenced(t *testing.T) {
	store, req := setupRunnerWrapperRuntime(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runRunnerWrapper(ctx, req) }()
	run := waitForWrapperHeartbeat(t, store, req)
	if run.LeaseState != string(LeaseStateRunning) {
		t.Fatalf("wrapper heartbeat should move claimed run to running: %#v", run)
	}
	run.LeaseGeneration++
	if err := store.UpsertRun(run); err != nil {
		t.Fatal(err)
	}
	if err := waitForWrapperDone(t, done); err != nil {
		t.Fatal(err)
	}
	assertRunnerStatusExitCode(t, req.Start.StatusPath, 130)
	waitForFileText(t, req.Start.RawLogPath, "lease generation advanced")
}

func TestExternalReviewContainment(t *testing.T) {
	slowTest(t)
	for _, tc := range []struct {
		name     string
		mode     string
		exitCode int
		outcome  AttemptOutcome
		reason   string
	}{
		{"root exit with inherited pipe publishes status before group teardown", "exit-descendant", 0, "", ""},
		{"overflow publishes bounded failure before group teardown", "overflow-descendant", completionAuthoritativeRawLogOverflowExitCode, AttemptOutcomeFailed, "raw log exceeded"},
		{"interruption publishes 130 before group teardown", "interrupt-descendant", 130, AttemptOutcomeInterrupted, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			statusPath := filepath.Join(dir, "status.json")
			pidPath := filepath.Join(dir, "descendant.pid")
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, "-test.run=^TestExternalReviewContainmentHelper$")
			cmd.Env = append(os.Environ(),
				"TUSKER_CONTAINMENT_HELPER=1",
				"TUSKER_CONTAINMENT_MODE="+tc.mode,
				"TUSKER_CONTAINMENT_DIR="+dir,
				"TUSKER_STATE_ROOT="+filepath.Join(dir, "state"),
			)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if tc.mode == "interrupt-descendant" {
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				helperPID := cmd.Process.Pid
				waitForPIDFile(t, pidPath)
				if err := syscall.Kill(helperPID, syscall.SIGTERM); err != nil {
					_ = cmd.Process.Kill()
					t.Fatalf("interrupt contained wrapper: %v", err)
				}
				_ = cmd.Wait()
			} else {
				if err := cmd.Run(); err == nil {
					t.Fatal("contained wrapper helper survived its own terminal group reap")
				}
			}
			waitForStatusFile(t, statusPath)
			status, err := readRunnerProcessStatus(statusPath)
			if err != nil {
				t.Fatal(err)
			}
			if status.ExitCode != tc.exitCode {
				t.Fatalf("terminal status = %#v, want exit code %d", status, tc.exitCode)
			}
			if tc.outcome != "" && AttemptOutcome(status.Outcome) != tc.outcome {
				t.Fatalf("terminal status outcome = %#v, want %s", status, tc.outcome)
			}
			if tc.reason != "" && !strings.Contains(status.Reason, tc.reason) {
				t.Fatalf("terminal status reason = %q, want substring %q", status.Reason, tc.reason)
			}
			pidRaw, err := readText(pidPath)
			if err != nil {
				t.Fatal(err)
			}
			pid := atoiSafe(strings.TrimSpace(pidRaw))
			if pid <= 0 {
				t.Fatalf("invalid contained descendant pid %q", pidRaw)
			}
			deadline := time.Now().Add(2 * time.Second)
			for processExists(pid) && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if processExists(pid) {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				t.Fatalf("contained descendant %d survived terminal group reap", pid)
			}
		})
	}

	t.Run("reap refuses stale or foreign process groups", func(t *testing.T) {
		if reapContainedProcessGroup(0, os.Getpid()) {
			t.Fatal("empty containment pgid was signalled")
		}
		foreign := exec.Command("sleep", "30")
		foreign.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := foreign.Start(); err != nil {
			t.Fatal(err)
		}
		foreignPID := foreign.Process.Pid
		defer func() {
			if processExists(foreignPID) {
				_ = syscall.Kill(-foreignPID, syscall.SIGKILL)
			}
			_ = foreign.Wait()
		}()
		if reapContainedProcessGroup(foreignPID, os.Getpid()) {
			t.Fatal("a group not led by the caller was signalled")
		}
		if !processExists(foreignPID) {
			t.Fatal("foreign process group was killed by a stale containment check")
		}
		if !reapContainedProcessGroup(foreignPID, foreignPID) {
			t.Fatal("still-owned contained group was not reaped")
		}
		deadline := time.Now().Add(2 * time.Second)
		for processExists(foreignPID) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if processExists(foreignPID) {
			t.Fatalf("owned contained group leader %d survived its reap", foreignPID)
		}
	})
}

func TestExternalReviewContainmentHelper(t *testing.T) {
	if os.Getenv("TUSKER_CONTAINMENT_HELPER") != "1" {
		return
	}
	dir := os.Getenv("TUSKER_CONTAINMENT_DIR")
	store, req := setupRunnerWrapperRuntime(t)
	req.ContainmentPGID = os.Getpid()
	req.Start.Lane = runLaneReview
	req.Start.StatusPath = filepath.Join(dir, "status.json")
	req.Start.RawLogPath = filepath.Join(dir, "raw.log")
	req.Start.RawLogMaxBytes = 1024
	pidPath := filepath.Join(dir, "descendant.pid")
	var script string
	switch os.Getenv("TUSKER_CONTAINMENT_MODE") {
	case "exit-descendant":
		script = fmt.Sprintf("sleep 60 & echo $! > %q", pidPath)
	case "overflow-descendant":
		bigfile := filepath.Join(dir, "overflow.txt")
		if err := os.WriteFile(bigfile, []byte(strings.Repeat("x", 4096)), 0o600); err != nil {
			t.Fatal(err)
		}
		script = fmt.Sprintf("sleep 60 & echo $! > %q; cat %q", pidPath, bigfile)
	case "interrupt-descendant":
		script = fmt.Sprintf("sleep 60 & echo $! > %q; sleep 60", pidPath)
	default:
		t.Fatal("unknown containment helper mode")
	}
	req.Start.Command = ""
	req.Start.CommandArgv = []string{"/bin/sh", "-c", script}
	_ = store
	_ = runRunnerWrapper(context.Background(), req)
	t.Fatal("contained wrapper returned without terminal group reap")
}

func TestDaemonStopDrain(t *testing.T) {
	stateRoot := filepath.Join(t.TempDir(), "state")
	store, err := OpenRuntimeStore(stateRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cmd := exec.Command("sleep", "5")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	closeStdin := attachDevNullStdin(cmd)
	defer closeStdin()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	pgid := processGroupID(pid)
	startedAt := recordedProcessStartTime(pid, time.Now().UTC().Format(time.RFC3339))
	defer func() {
		if processExists(pid) {
			_ = syscall.Kill(-pgid, syscall.SIGTERM)
		}
		_ = cmd.Wait()
	}()
	if err := store.UpsertRun(RunStatus{
		ProjectID:        "project-1",
		RecordID:         "APP-T-0001",
		ItemID:           "APP-T-0001",
		Runner:           string(RunnerCodexAppServer),
		Lane:             runLaneExecute,
		LeaseState:       string(LeaseStateRunning),
		LeaseOwner:       "attempt-wrapper",
		LeaseGeneration:  1,
		AttemptOutcome:   string(AttemptOutcomeNone),
		ActiveAttemptID:  "attempt-wrapper",
		ProcessPID:       pid,
		ProcessPGID:      pgid,
		ProcessStartedAt: startedAt,
		AttemptCount:     1,
	}); err != nil {
		t.Fatal(err)
	}
	drained, err := waitForWrapperDrain(store, 150*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if drained {
		t.Fatal("expected drain to time out while wrapper process is live")
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	_ = cmd.Wait()
	drained, err = waitForWrapperDrain(store, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !drained {
		t.Fatal("expected drain to complete after wrapper process exits")
	}
}

func setupRunnerWrapperRuntime(t *testing.T) (*RuntimeStore, runnerWrapperRequest) {
	t.Helper()
	dir := t.TempDir()
	stateRoot := filepath.Join(dir, "state")
	t.Setenv("TUSKER_STATE_ROOT", stateRoot)
	t.Setenv("TUSKER_WRAPPER_HEARTBEAT_MS", "50")
	t.Setenv("TUSKER_WRAPPER_STOP_TIMEOUT_MS", "200")
	store, err := OpenRuntimeStore(stateRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	req, err := runnerWrapperRequestForTest(dir)
	if err != nil {
		t.Fatal(err)
	}
	req.Start.Command = "sh -c 'sleep 30'"
	now := time.Now().UTC().Format(time.RFC3339)
	if err := store.UpsertRun(RunStatus{
		ProjectID:       req.Start.ProjectID,
		RecordID:        req.Start.RecordID,
		ItemID:          req.Start.ItemID,
		Runner:          req.Runner,
		Lane:            req.Start.Lane,
		LeaseState:      string(LeaseStateClaimed),
		LeaseOwner:      req.Start.AttemptID,
		LeaseGeneration: req.Start.LeaseGeneration,
		AttemptOutcome:  string(AttemptOutcomeNone),
		ActiveAttemptID: req.Start.AttemptID,
		WorkspacePath:   req.Start.WorkspacePath,
		PromptPath:      req.Start.PromptPath,
		EventSinkPath:   req.Start.EventSinkPath,
		RawLogPath:      req.Start.RawLogPath,
		StatusPath:      req.Start.StatusPath,
		WorkRevision:    req.Start.WorkRevision,
		AttemptCount:    1,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatal(err)
	}
	return store, req
}

func waitForWrapperHeartbeat(t *testing.T, store *RuntimeStore, req runnerWrapperRequest) RunStatus {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		run, err := store.FindRun(req.Start.RecordID)
		if err == nil && run != nil && strings.TrimSpace(run.LastHeartbeatAt) != "" && run.ProcessPID > 0 {
			return *run
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for wrapper heartbeat for %s", req.Start.RecordID)
	return RunStatus{}
}

func waitForWrapperDone(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for wrapper to stop")
		return nil
	}
}

func waitForPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := readText(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(raw))
			if parseErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for pid file: %s", path)
	return 0
}

func assertRunnerStatusExitCode(t *testing.T, statusPath string, expected int) {
	t.Helper()
	waitForStatusFile(t, statusPath)
	status, err := readRunnerProcessStatus(statusPath)
	if err != nil {
		t.Fatal(err)
	}
	if status.ExitCode != expected {
		t.Fatalf("expected runner exit code %d, got %#v", expected, status)
	}
}

func wrapperStatusPathForTest(dir string) string {
	return filepath.Join(dir, "runner.status.json")
}

func runnerWrapperRequestForTest(dir string) (runnerWrapperRequest, error) {
	promptPath := filepath.Join(dir, "prompt.md")
	eventPath := filepath.Join(dir, "events.jsonl")
	rawLogPath := filepath.Join(dir, "raw.log")
	statusPath := wrapperStatusPathForTest(dir)
	notePath := filepath.Join(dir, "task.md")
	if err := writeText(promptPath, "test prompt\n"); err != nil {
		return runnerWrapperRequest{}, err
	}
	if err := writeText(notePath, "---\nid: APP-T-0001\nstatus: ready\n---\n"); err != nil {
		return runnerWrapperRequest{}, err
	}
	return runnerWrapperRequest{
		Runner: string(RunnerCodexExec),
		Start: StartRequest{
			ProjectID: "project-1", RecordID: "APP-T-0001", ItemID: "APP-T-0001", AttemptID: "attempt-wrapper",
			Lane: runLaneExecute, WorkRevision: 1, LeaseGeneration: 1, ActiveStates: []string{"ready", "rework"},
			WorkingDir: dir, WorkspacePath: dir, RepoRoot: dir, PromptPath: promptPath, EventSinkPath: eventPath,
			RawLogPath: rawLogPath, StatusPath: statusPath, Command: "sh -c 'sleep 5'", NotePath: notePath, VaultPath: dir,
		},
	}, nil
}

func TestRunnerWrapperStartFailureCodeKeepsConfigInvalid(t *testing.T) {
	err := fmt.Errorf("start: %w", tuskerError(errorConfigInvalid, "Devin ACP model configuration failed"))
	if got := runnerWrapperStartFailureCode(err); got != RunFailureConfigInvalid {
		t.Fatalf("config error code = %q, want %q", got, RunFailureConfigInvalid)
	}
	if got := runnerWrapperStartFailureCode(errors.New("exec: not found")); got != "" {
		t.Fatalf("untyped start error code = %q, want empty", got)
	}
}
