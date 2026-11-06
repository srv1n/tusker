package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	runnercore "tusker/internal/runner"
)

type codexRPCResponse struct {
	result json.RawMessage
	err    string
}

type codexLiveHandle struct {
	projectID       string
	recordID        string
	itemID          string
	attemptID       string
	leaseGeneration int
	eventSinkPath   string
	rawLogPath      string
	statusPath      string
	runner          RunnerName
	policy          CodexPolicy
	privateFolders  []string
	activeStates    []string
	notePath        string
	processPGID     int
	rawLog          *boundedRawLogWriter
	rawLogMu        sync.Mutex
	drainClosing    atomic.Bool
	ioFailure       atomic.Int32
	requestedExit   atomic.Int32
	exitObserved    atomic.Bool

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
	ioWG   sync.WaitGroup

	writeMu   sync.Mutex
	stateMu   sync.RWMutex
	pendingMu sync.Mutex
	pending   map[string]chan codexRPCResponse
	nextID    atomic.Int64

	threadID     string
	messageRef   string
	turnID       string
	turnIndex    int
	eventLog     *EventLog
	runtimeStore *RuntimeStore
	interrupted  atomic.Bool
	eventFailed  atomic.Bool
	criticalOnce sync.Once
	doneOnce     sync.Once
}

func shouldUseLiveCodex(command string) bool {
	command = strings.TrimSpace(command)
	return command == "" || strings.Contains(command, "app-server")
}

func startLiveCodex(ctx context.Context, req StartRequest, resume *ResumeRequest) (*StartResult, error) {
	command := strings.TrimSpace(req.Command)
	if command == "" {
		command = "codex app-server"
	}
	command = runnerCommandWithPathPrefix(command, req.RunnerPathPrefix)
	if err := ensureDir(filepath.Dir(req.RawLogPath)); err != nil {
		return nil, err
	}
	if err := ensureDir(filepath.Dir(req.StatusPath)); err != nil {
		return nil, err
	}
	workspaceCWD, err := runnerWorkspaceCWD(RunnerCodex, req.WorkspacePath)
	if err != nil {
		return nil, err
	}
	policy := codexPolicyForLane(req.CodexPolicy, req.Lane)
	cmd := exec.CommandContext(ctx, "sh", "-lc", command)
	cmd.Dir = workspaceCWD
	if err := assertRunnerCommandDir(RunnerCodex, cmd.Dir, req.WorkspacePath); err != nil {
		return nil, err
	}
	cmd.Env = runnerEnv(runnerLaunchEnv{
		WorkspaceStrategy: req.WorkspaceStrategy,
		ProjectID:         req.ProjectID, RecordID: req.RecordID, ItemID: req.ItemID, AttemptID: req.AttemptID,
		Lane: req.Lane, WorkRevision: req.WorkRevision, LeaseGeneration: req.LeaseGeneration, WorkspacePath: workspaceCWD, RepoRoot: req.RepoRoot,
		PromptPath: req.PromptPath, EventSinkPath: req.EventSinkPath, RawLogPath: req.RawLogPath, StatusPath: req.StatusPath,
		RunnerPathPrefix: req.RunnerPathPrefix,
		NotePath:         req.NotePath, VaultPath: req.VaultPath,
		RunnerProfile: req.RunnerProfile, RunnerHarness: req.RunnerHarness, RunnerModel: req.RunnerModel, RunnerEffort: req.RunnerEffort,
		CodexPolicy: policy,
	})
	if req.ContainmentPGID <= 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	rawLog, err := openNativeRunnerRawLog(req, resume != nil)
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if _, err := rawLog.Write([]byte(codexDispatchPolicyLogLine(policy) + "\n")); err != nil {
		_ = stdin.Close()
		_ = rawLog.close()
		return nil, err
	}
	pipes, err := openNativeRunnerPipes(cmd)
	if err != nil {
		_ = stdin.Close()
		_ = rawLog.close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		pipes.close()
		_ = stdin.Close()
		_ = rawLog.close()
		return nil, err
	}
	pipes.closeWriters()
	childPGID := processGroupID(cmd.Process.Pid)
	if req.ContainmentPGID > 0 && childPGID != req.ContainmentPGID {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		pipes.close()
		_ = rawLog.close()
		return nil, tuskerError(errorInvalidTransition, fmt.Sprintf("Codex child escaped wrapper containment: pid=%d pgid=%d expected=%d", cmd.Process.Pid, childPGID, req.ContainmentPGID))
	}
	runtimeStore, _ := OpenRuntimeStore(DefaultStateRoot())
	handle := &codexLiveHandle{
		projectID:       req.ProjectID,
		recordID:        req.RecordID,
		itemID:          req.ItemID,
		attemptID:       req.AttemptID,
		leaseGeneration: req.LeaseGeneration,
		eventSinkPath:   req.EventSinkPath,
		rawLogPath:      req.RawLogPath,
		rawLog:          rawLog,
		statusPath:      req.StatusPath,
		runner:          RunnerCodex,
		policy:          policy,
		privateFolders:  append([]string(nil), req.PrivateFolders...),
		activeStates:    append([]string{}, req.ActiveStates...),
		notePath:        req.NotePath,
		processPGID:     childPGID,
		turnIndex:       -1,
		eventLog:        NewEventLog(req.EventSinkPath),
		runtimeStore:    runtimeStore,
		cmd:             cmd,
		stdin:           stdin,
		stdout:          pipes.stdout,
		stderr:          pipes.stderr,
		pending:         map[string]chan codexRPCResponse{},
	}
	handle.nextID.Store(1)
	liveRegistry.Register(handle)
	handle.ioWG.Add(2)
	go handle.readStdout()
	go handle.readStderr()
	go handle.waitForExit()
	ready := false
	defer func() {
		if !ready {
			killNativeRunnerProcess(cmd)
		}
	}()

	if err := handle.initialize(); err != nil {
		_ = handle.Interrupt(context.Background())
		liveRegistry.Unregister(handle.attemptID)
		return nil, err
	}

	threadID, err := handle.threadStart(workspaceCWD)
	if err != nil {
		_ = handle.Interrupt(context.Background())
		liveRegistry.Unregister(handle.attemptID)
		return nil, err
	}
	handle.setThreadID(threadID)

	prompt, err := readText(req.PromptPath)
	if err != nil {
		return nil, err
	}
	turnID, err := handle.turnStart(threadID, prompt)
	if err != nil {
		return nil, err
	}
	handle.setTurnID(turnID)

	pid := cmd.Process.Pid
	processStartedAt := recordedProcessStartTime(pid, time.Now().UTC().Format(time.RFC3339))
	_, messageRef, _, _ := handle.liveState()
	ready = true
	return &StartResult{
		SessionRef:   threadID,
		MessageRef:   messageRef,
		StartedAt:    processStartedAt,
		PID:          pid,
		PGID:         processGroupID(pid),
		ProcessStart: processStartedAt,
		StatusPath:   req.StatusPath,
		Capabilities: RunnerCapabilities{StructuredEvents: true, ResumeSession: false, ExplicitApprovals: true, Heartbeats: true, MachineFinalStatus: true, UsageMetrics: true},
		Completed:    false,
		Outcome:      AttemptOutcomeNone,
	}, nil
}

func (h *codexLiveHandle) AttemptID() string  { return h.attemptID }
func (h *codexLiveHandle) ProjectID() string  { return h.projectID }
func (h *codexLiveHandle) RecordID() string   { return h.recordID }
func (h *codexLiveHandle) ItemID() string     { return h.itemID }
func (h *codexLiveHandle) Runner() RunnerName { return h.runner }

func (h *codexLiveHandle) liveState() (threadID, messageRef, turnID string, turnIndex int) {
	h.stateMu.RLock()
	defer h.stateMu.RUnlock()
	return h.threadID, h.messageRef, h.turnID, h.turnIndex
}

func (h *codexLiveHandle) setThreadID(value string) {
	h.stateMu.Lock()
	h.threadID = value
	h.stateMu.Unlock()
}

func (h *codexLiveHandle) setMessageRef(value string) {
	h.stateMu.Lock()
	h.messageRef = value
	h.stateMu.Unlock()
}

func (h *codexLiveHandle) setTurnID(value string) {
	h.stateMu.Lock()
	h.turnID = value
	h.stateMu.Unlock()
}

func (h *codexLiveHandle) resetTurnState() {
	h.stateMu.Lock()
	h.turnID = ""
	h.turnIndex = -1
	h.stateMu.Unlock()
}

func (h *codexLiveHandle) setTurnIndexIfUnset(value int) {
	h.stateMu.Lock()
	if h.turnIndex < 0 {
		h.turnIndex = value
	}
	h.stateMu.Unlock()
}

func (h *codexLiveHandle) Interrupt(ctx context.Context) error {
	h.interrupted.Store(true)
	threadID, _, turnID, _ := h.liveState()
	var requestErr error
	if threadID != "" && turnID != "" {
		requestErr = h.request(ctx, "turn/interrupt", map[string]any{
			"threadId": threadID,
			"turnId":   turnID,
		}, nil)
	}
	if h.cmd != nil && h.cmd.Process != nil {
		if err := h.signalProcess(syscall.SIGINT); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
		return nil
	}
	return requestErr
}

func (h *codexLiveHandle) initialize() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := h.request(ctx, "initialize", map[string]any{
		"clientInfo": map[string]any{
			"name":    "tusker",
			"version": "dev",
		},
		"capabilities": map[string]any{
			"experimentalApi": true,
		},
	}, nil); err != nil {
		return err
	}
	return h.notify("initialized", nil)
}

func (h *codexLiveHandle) threadStart(cwd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), h.readTimeout())
	defer cancel()
	var resp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	err := h.request(ctx, "thread/start", map[string]any{
		"cwd":            cwd,
		"approvalPolicy": h.policy.ApprovalPolicy,
		"sandbox":        h.policy.ThreadSandbox,
	}, &resp)
	return resp.Thread.ID, err
}

func (h *codexLiveHandle) turnStart(threadID, prompt string) (string, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var resp struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	err := h.request(ctx, "turn/start", map[string]any{
		"threadId":       threadID,
		"cwd":            h.cmd.Dir,
		"approvalPolicy": h.policy.ApprovalPolicy,
		"sandboxPolicy":  codexTurnSandboxPolicy(h.policy, h.cmd.Dir),
		"input": []map[string]any{
			{"type": "text", "text": prompt, "text_elements": []any{}},
		},
	}, &resp)
	return resp.Turn.ID, err
}

// deliverAgentMessage steers the exact active regular turn. expectedTurnId is
// the fence: a completed/replaced turn refuses the delivery instead of sending
// context to whichever turn happens to be newest.
func (h *codexLiveHandle) deliverAgentMessage(message AgentMessage) error {
	threadID, _, turnID, _ := h.liveState()
	if threadID == "" || turnID == "" {
		return errors.New("Codex conversation has no active steerable turn")
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.readTimeout())
	defer cancel()
	var response struct {
		TurnID string `json:"turnId"`
	}
	err := h.request(ctx, "turn/steer", map[string]any{
		"threadId": threadID, "expectedTurnId": turnID, "clientUserMessageId": message.ID,
		"input": []map[string]any{{"type": "text", "text": message.Body, "text_elements": []any{}}},
	}, &response)
	if err == nil && response.TurnID != turnID {
		return errors.New("Codex steer receipt named a different turn")
	}
	return err
}

func codexTurnSandboxPolicy(policy CodexPolicy, cwd string) map[string]any {
	policy = withDefaultCodexPolicy(policy)
	switch strings.TrimSpace(policy.TurnSandboxPolicy) {
	case "danger-full-access":
		return map[string]any{"type": "dangerFullAccess"}
	case "read-only":
		return map[string]any{"type": "readOnly", "networkAccess": false}
	default:
		networkAccess := false
		if policy.TurnSandboxNetwork != nil {
			networkAccess = *policy.TurnSandboxNetwork
		}
		return map[string]any{
			"type":                "workspaceWrite",
			"writableRoots":       []string{cwd},
			"networkAccess":       networkAccess,
			"excludeTmpdirEnvVar": false,
			"excludeSlashTmp":     false,
		}
	}
}

func codexDispatchPolicyLogLine(policy CodexPolicy) string {
	return fmt.Sprintf("codex app-server dispatch policy: max_turns=%d read_timeout_ms=%d stall_timeout_ms=%d approval_policy=%s thread_sandbox=%s turn_sandbox_policy=%s",
		policy.MaxTurns, policy.ReadTimeoutMS, policy.StallTimeoutMS, policy.ApprovalPolicy, policy.ThreadSandbox, policy.TurnSandboxPolicy)
}

func (h *codexLiveHandle) readTimeout() time.Duration {
	if h.policy.ReadTimeoutMS <= 0 {
		return 30 * time.Second
	}
	return time.Duration(h.policy.ReadTimeoutMS) * time.Millisecond
}

func (h *codexLiveHandle) notify(method string, params any) error {
	return h.writeJSON(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (h *codexLiveHandle) request(ctx context.Context, method string, params any, out any) error {
	id := strconv.FormatInt(h.nextID.Add(1), 10)
	ch := make(chan codexRPCResponse, 1)
	h.pendingMu.Lock()
	h.pending[id] = ch
	h.pendingMu.Unlock()
	defer func() {
		h.pendingMu.Lock()
		delete(h.pending, id)
		h.pendingMu.Unlock()
	}()
	if err := h.writeJSON(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case resp := <-ch:
		if resp.err != "" {
			return fmt.Errorf("%s failed: %s", method, resp.err)
		}
		if out != nil && len(resp.result) > 0 {
			return json.Unmarshal(resp.result, out)
		}
		return nil
	}
}

func (h *codexLiveHandle) writeJSON(payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	_, err = h.stdin.Write(append(raw, '\n'))
	return err
}

func (h *codexLiveHandle) readStdout() {
	defer h.ioWG.Done()
	defer h.closeRuntimeStore()
	defer h.stdout.Close()
	reader := bufio.NewReaderSize(h.stdout, 64*1024)
	const maxLine = 4 * 1024 * 1024
	for {
		var line []byte
		length := 0
		for {
			fragment, err := reader.ReadSlice('\n')
			length += len(fragment)
			if length > maxLine {
				if !h.appendCriticalEvent("stdout_line_oversized", map[string]any{"byte_length": length}) {
					return
				}
				h.failCriticalRunnerIO("stdout line exceeded byte limit", errors.New("protocol output was truncated"))
				return
			}
			line = append(line, fragment...)
			if err == bufio.ErrBufferFull {
				continue
			}
			if err != nil && err != io.EOF {
				if !h.drainClosing.Load() {
					h.failCriticalRunnerIO("stdout read failed", err)
				}
				return
			}
			if len(line) > 0 {
				text := strings.TrimSuffix(string(line), "\n")
				if err := h.appendRawLogLine(text); err != nil {
					return
				}
				h.handleStdoutLine(text)
			}
			if err == io.EOF {
				return
			}
			break
		}
	}
}

func (h *codexLiveHandle) readStderr() {
	defer h.ioWG.Done()
	defer h.stderr.Close()
	scanner := bufio.NewScanner(h.stderr)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 4*1024*1024)
	for scanner.Scan() {
		if err := h.appendRawLogLine(scanner.Text()); err != nil {
			return
		}
	}
	if err := scanner.Err(); err != nil && !h.drainClosing.Load() {
		h.failCriticalRunnerIO("stderr scan failed", err)
	}
}

func (h *codexLiveHandle) handleStdoutLine(line string) {
	if sessionRef := extractSessionRefFromJSON(line); sessionRef != "" {
		h.setThreadID(sessionRef)
	}
	if messageRef := extractMessageRefFromJSON(line); messageRef != "" {
		h.setMessageRef(messageRef)
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return
	}
	idRaw, hasID := msg["id"]
	methodRaw, hasMethod := msg["method"]
	if hasMethod && hasID {
		h.handleServerRequest(stringValueFromRaw(methodRaw), normalizeRequestID(idRaw), msg["params"])
		return
	}
	if hasID {
		id := normalizeRequestID(idRaw)
		h.pendingMu.Lock()
		ch := h.pending[id]
		delete(h.pending, id)
		h.pendingMu.Unlock()
		if ch != nil {
			if errRaw, ok := msg["error"]; ok {
				ch <- codexRPCResponse{err: decodeRPCError(errRaw)}
			} else {
				ch <- codexRPCResponse{result: msg["result"]}
			}
		}
		return
	}
	if hasMethod {
		h.handleNotification(stringValueFromRaw(methodRaw), msg["params"])
	}
}

func (h *codexLiveHandle) handleServerRequest(method, id string, params json.RawMessage) {
	if dispatch := dispatchCodexExtensionToolRequest(method, params, h.policy.Extensions, h.notePath); dispatch.Handled {
		h.recordExtensionToolDispatch(method, dispatch)
		if dispatch.Error != "" {
			h.writeRPCError(id, -32000, dispatch.Error)
			return
		}
		h.writeRPCResult(id, dynamicToolCallResponse(dispatch.Result))
		return
	}

	switch method {
	case "item/commandExecution/requestApproval":
		decision, awaited := h.awaitCodexAgentAccessApproval(method, id, params)
		if !awaited {
			decision = h.evaluateCommandApproval(params)
		}
		h.recordApprovalDecision(method, decision)
		h.writeRPCResult(id, appServerApprovalResult(decision, "accept", "reject"))
	case "item/fileChange/requestApproval":
		decision := h.evaluateFileChangeApproval(params)
		h.recordApprovalDecision(method, decision)
		h.writeRPCResult(id, appServerApprovalResult(decision, "accept", "reject"))
	case "item/tool/requestUserInput":
		var payload struct {
			Questions []struct {
				ID string `json:"id"`
			} `json:"questions"`
		}
		answers := map[string]any{}
		if json.Unmarshal(params, &payload) == nil {
			for _, question := range payload.Questions {
				if strings.TrimSpace(question.ID) == "" {
					continue
				}
				answers[question.ID] = map[string]any{"answers": []string{}}
			}
		}
		h.writeRPCResult(id, map[string]any{"answers": answers})
	case "item/permissions/requestApproval":
		decision := h.rejectApproval("permissions", true, "permission approval requests require elevated or human-scoped access; Tusker rejects them instead of granting permissions", approvalSubjectFromParams(params))
		h.recordApprovalDecision(method, decision)
		h.writeRPCError(id, -32000, decision.Reason)
	case "mcpServer/elicitation/request":
		h.writeRPCResult(id, map[string]any{"action": "cancel", "content": nil, "_meta": nil})
	case "applyPatchApproval":
		decision := h.evaluateFileChangeApproval(params)
		h.recordApprovalDecision(method, decision)
		h.writeRPCResult(id, appServerApprovalResult(decision, "approved", "denied"))
	case "execCommandApproval":
		decision, awaited := h.awaitCodexAgentAccessApproval(method, id, params)
		if !awaited {
			decision = h.evaluateCommandApproval(params)
		}
		h.recordApprovalDecision(method, decision)
		h.writeRPCResult(id, appServerApprovalResult(decision, "approved", "denied"))
	case "account/chatgptAuthTokens/refresh":
		h.writeRPCError(id, -32000, "chatgpt auth token refresh is not available in the Tusker runner")
	default:
		h.writeRPCError(id, -32601, "unsupported Codex app-server request: "+method)
	}
}

type codexApprovalDecision struct {
	RequestType string
	Decision    string
	Reason      string
	Subject     string
	Mutating    bool
}

func (h *codexLiveHandle) evaluateCommandApproval(params json.RawMessage) codexApprovalDecision {
	payload := approvalPayload(params)
	command := firstNonEmpty(
		strings.TrimSpace(stringValue(payload["command"])),
		strings.TrimSpace(stringValue(payload["cmd"])),
		strings.Join(stringListFromAny(payload["argv"]), " "),
	)
	destructive := destructiveAgentCommand(command)
	writesWorkspace := commandWritesWorkspace(command)
	if reason := commandPolicyRejectReason(h.policy, runnercore.CommandPolicyRequest{Mutating: writesWorkspace, Destructive: destructive, ReviewOnly: activeCodexPolicyIsReviewOnly(h.policy)}); reason != "" {
		return h.rejectApproval("command", commandLooksMutating(command), reason, command)
	}
	if destructive {
		return h.evaluateDestructiveCommandApproval(params)
	}
	mutating := commandLooksMutating(command)
	decision := codexApprovalDecision{RequestType: "command", Decision: "accept", Subject: command, Mutating: mutating}
	if command == "" {
		return h.rejectApproval("command", mutating, "command approval request is missing a command", "")
	}
	if reason := h.policyDenialReason(writesWorkspace); reason != "" {
		return h.rejectApproval("command", mutating, reason, command)
	}
	cwd := approvalCWD(payload, h.workspaceRoot())
	if ok, reason := h.pathAllowed(cwd, h.workspaceRoot()); !ok {
		return h.rejectApproval("command", mutating, "command approval rejected: cwd "+reason, command)
	}
	if commandMentionsSecretPath(command) {
		return h.rejectApproval("command", mutating, "command approval rejected: command references a secret path", command)
	}
	return decision
}

func (h *codexLiveHandle) evaluateFileChangeApproval(params json.RawMessage) codexApprovalDecision {
	paths := approvalPaths(params)
	subject := strings.Join(paths, ",")
	if subject == "" {
		subject = approvalSubjectFromParams(params)
	}
	if reason := h.policyDenialReason(true); reason != "" {
		return h.rejectApproval("file_change", true, reason, subject)
	}
	if len(paths) == 0 {
		return h.rejectApproval("file_change", true, "file change approval request did not include changed paths", subject)
	}
	payload := approvalPayload(params)
	cwd := approvalCWD(payload, h.workspaceRoot())
	if reason := commandPolicyRejectReason(h.policy, runnercore.CommandPolicyRequest{Mutating: true, ReviewOnly: activeCodexPolicyIsReviewOnly(h.policy)}); reason != "" {
		return h.rejectApproval("file_change", true, reason, subject)
	}
	for _, path := range paths {
		if approvalPathLooksSecret(path) {
			return h.rejectApproval("file_change", true, "file change approval rejected: secret path is not writable", path)
		}
		checkedPath := path
		if !filepath.IsAbs(checkedPath) {
			checkedPath = filepath.Join(cwd, checkedPath)
		}
		if ok, reason := h.pathAllowed(checkedPath, h.workspaceRoot()); !ok {
			return h.rejectApproval("file_change", true, "file change approval rejected: path "+reason, path)
		}
	}
	return codexApprovalDecision{RequestType: "file_change", Decision: "accept", Subject: subject, Mutating: true}
}

func (h *codexLiveHandle) rejectApproval(requestType string, mutating bool, reason, subject string) codexApprovalDecision {
	return codexApprovalDecision{
		RequestType: requestType,
		Decision:    "reject",
		Reason:      reason,
		Subject:     subject,
		Mutating:    mutating,
	}
}

func (h *codexLiveHandle) policyDenialReason(mutating bool) string {
	activeSandbox := firstNonEmpty(strings.TrimSpace(h.policy.TurnSandboxPolicy), strings.TrimSpace(h.policy.ThreadSandbox))
	if mutating && activeSandbox == "read-only" {
		return "read-only sandbox rejects mutating approval requests"
	}
	return approvalPolicyHumanOnlyReason(h.policy.ApprovalPolicy)
}

func (h *codexLiveHandle) workspaceRoot() string {
	if h.cmd == nil {
		return ""
	}
	return h.cmd.Dir
}

func (h *codexLiveHandle) pathAllowed(path, workspaceRoot string) (bool, string) {
	workspaceRoot = strings.TrimSpace(workspaceRoot)
	if workspaceRoot == "" {
		return false, "has no prepared workspace"
	}
	cleanRoot, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return false, "has invalid workspace root"
	}
	cleanPath, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return false, "is invalid"
	}
	cleanRoot = filepath.Clean(cleanRoot)
	cleanPath = filepath.Clean(cleanPath)
	if resolvedRoot, err := filepath.EvalSymlinks(cleanRoot); err == nil {
		cleanRoot = filepath.Clean(resolvedRoot)
	}
	if resolvedPath, err := resolveExistingPath(cleanPath); err == nil {
		cleanPath = filepath.Clean(resolvedPath)
	}
	rel, err := filepath.Rel(cleanRoot, cleanPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, "escapes the prepared workspace"
	}
	return true, ""
}

func resolveExistingPath(path string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved, nil
	}
	parent := filepath.Dir(path)
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		return filepath.Join(resolvedParent, filepath.Base(path)), nil
	}
	return "", fmt.Errorf("path does not exist")
}

func appServerApprovalResult(decision codexApprovalDecision, acceptValue, rejectValue string) map[string]any {
	value := acceptValue
	if decision.Decision != "accept" {
		value = rejectValue
	}
	result := map[string]any{"decision": value}
	if decision.Reason != "" {
		result["reason"] = decision.Reason
	}
	return result
}

func approvalPayload(raw json.RawMessage) map[string]any {
	var payload map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &payload) != nil {
		return map[string]any{}
	}
	return payload
}

func approvalCWD(payload map[string]any, fallbackCWD string) string {
	if cwd := strings.TrimSpace(stringValue(payload["cwd"])); cwd != "" {
		return cwd
	}
	return fallbackCWD
}

func approvalSubjectFromParams(raw json.RawMessage) string {
	payload := approvalPayload(raw)
	for _, key := range []string{"command", "cmd", "reason", "path", "filePath", "file_path", "cwd"} {
		if value := strings.TrimSpace(stringValue(payload[key])); value != "" {
			return value
		}
	}
	return ""
}

func approvalPaths(raw json.RawMessage) []string {
	var value any
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return nil
	}
	var paths []string
	collectApprovalPaths(value, &paths)
	return uniqueNonEmptyStrings(paths)
}

func collectApprovalPaths(value any, paths *[]string) {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			collectApprovalPaths(item, paths)
		}
	case map[string]any:
		for key, nested := range typed {
			if approvalPathKey(key) {
				pathValues := stringsFromApprovalValue(nested)
				for _, path := range pathValues {
					*paths = append(*paths, path)
				}
				if len(pathValues) > 0 {
					continue
				}
			}
			collectApprovalPaths(nested, paths)
		}
	}
}

func approvalPathKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "path", "paths", "file", "files", "filepath", "file_path", "absolute_path", "relative_path":
		return true
	default:
		return false
	}
}

func stringsFromApprovalValue(value any) []string {
	switch typed := value.(type) {
	case string:
		return []string{typed}
	case []any:
		var out []string
		for _, item := range typed {
			out = append(out, stringsFromApprovalValue(item)...)
		}
		return out
	default:
		return nil
	}
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func commandLooksMutating(command string) bool {
	lower := strings.ToLower(strings.TrimSpace(command))
	if lower == "" {
		return false
	}
	if destructiveCommandUsesProtectedDevice(lower) || commandContainsUnsafeGitMutation(lower) {
		return true
	}
	if strings.Contains(lower, ">>") || strings.Contains(lower, " >") || strings.Contains(lower, "| tee") || strings.Contains(lower, " tee ") {
		return true
	}
	for _, marker := range []string{
		"touch ", "rm ", "rm -", "mv ", "cp ", "mkdir ", "rmdir ", "chmod ", "chown ", "ln -",
		"apply_patch", "sed -i", "perl -pi", "go mod tidy", "npm install", "npm update", "pnpm install",
		"yarn add", "yarn install", "bun add", "cargo update", "pip install",
		".write(", "write_text(", "create(", "open(",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// commandWritesWorkspace is broader than commandLooksMutating: routine Git
// staging and commits write the repository, but do not need a destructive
// allow-once card. Keeping those classifications separate lets project-write
// execute them while the review lane still rejects them.
func commandWritesWorkspace(command string) bool {
	if commandLooksMutating(command) {
		return true
	}
	subcommand, _, ok := gitCommandParts(command)
	return ok && (subcommand == "add" || subcommand == "commit")
}

func commandContainsUnsafeGitMutation(command string) bool {
	subcommand, args, ok := gitCommandParts(command)
	if !ok {
		return false
	}
	switch subcommand {
	case "reset":
		return gitHasFlag(args, "--hard")
	case "clean":
		return gitHasForceFlag(args) && !gitHasFlag(args, "-n", "--dry-run")
	case "restore":
		// A restore request with no path is not safely scoped; classify it so
		// the boundary can reject it instead of letting it fall through.
		return true
	case "checkout":
		return len(gitPathArguments(subcommand, args)) > 0 || gitHasFlag(args, "-f", "--force")
	case "push":
		return gitHasForceFlag(args) || gitHasForceRefspec(args)
	case "branch":
		return gitHasFlag(args, "-d", "-D", "--delete")
	default:
		return false
	}
}

// gitCommandParts recognizes the installed Git CLI's command prefix without
// trying to interpret the shell. The caller still rejects shell operators,
// substitutions and wildcards before trusting any extracted target.
func gitCommandParts(command string) (string, []string, bool) {
	fields, err := shellLikeFields(command)
	if err != nil {
		return "", nil, false
	}
	for i, field := range fields {
		if strings.ToLower(filepath.Base(field)) != "git" {
			continue
		}
		j := i + 1
		for j < len(fields) {
			rawOption := fields[j]
			option := strings.ToLower(rawOption)
			switch {
			case rawOption == "-c" || rawOption == "-C" || option == "--git-dir" || option == "--work-tree" || option == "--namespace" || option == "--exec-path" || option == "--super-prefix" || option == "--config-env":
				j += 2
			case strings.HasPrefix(rawOption, "-c") && len(rawOption) > 2,
				strings.HasPrefix(rawOption, "-C") && len(rawOption) > 2,
				strings.HasPrefix(option, "--git-dir=") || strings.HasPrefix(option, "--work-tree=") || strings.HasPrefix(option, "--namespace=") || strings.HasPrefix(option, "--exec-path=") || strings.HasPrefix(option, "--super-prefix=") || strings.HasPrefix(option, "--config-env="):
				j++
			case strings.HasPrefix(option, "-"):
				j++
			default:
				return strings.ToLower(filepath.Base(fields[j])), fields[j+1:], true
			}
		}
	}
	return "", nil, false
}

// gitCommandUsesAlternateRepository identifies Git's process-wide repository
// redirection options. Their targets are not safely represented by the
// callback's ordinary cwd, so callers must reject them before auto-accepting
// or persisting a one-time destructive approval.
func gitCommandUsesAlternateRepository(command string) bool {
	fields, err := shellLikeFields(command)
	if err != nil {
		return false
	}
	for i, field := range fields {
		if strings.ToLower(filepath.Base(field)) != "git" {
			continue
		}
		for j := i + 1; j < len(fields); j++ {
			rawOption := fields[j]
			option := strings.ToLower(rawOption)
			switch {
			case rawOption == "-C" || option == "--git-dir" || option == "--work-tree":
				return true
			case strings.HasPrefix(rawOption, "-C") && len(rawOption) > 2,
				strings.HasPrefix(option, "--git-dir=") || strings.HasPrefix(option, "--work-tree="):
				return true
			case rawOption == "-c" || option == "--namespace" || option == "--exec-path" || option == "--super-prefix" || option == "--config-env":
				j++
			case strings.HasPrefix(rawOption, "-c") && len(rawOption) > 2,
				strings.HasPrefix(option, "--namespace=") || strings.HasPrefix(option, "--exec-path=") || strings.HasPrefix(option, "--super-prefix=") || strings.HasPrefix(option, "--config-env="):
				continue
			case strings.HasPrefix(rawOption, "-"):
				continue
			default:
				return false
			}
		}
	}
	return false
}

func gitHasFlag(args []string, flags ...string) bool {
	for _, arg := range args {
		for _, flag := range flags {
			if strings.EqualFold(arg, flag) {
				return true
			}
			// Git accepts clustered short options (for example, `clean -fd`).
			// Only expand one-letter flags; long options and value-bearing
			// options must remain exact.
			if len(flag) == 2 && flag[0] == '-' && flag[1] != '-' && len(arg) > 2 && arg[0] == '-' && arg[1] != '-' && strings.Contains(strings.ToLower(arg[1:]), strings.ToLower(flag[1:])) {
				return true
			}
		}
	}
	return false
}

func gitHasForceFlag(args []string) bool {
	if gitHasFlag(args, "-f", "--force", "--force-with-lease") {
		return true
	}
	for _, arg := range args {
		if strings.HasPrefix(strings.ToLower(arg), "--force-with-lease=") {
			return true
		}
	}
	return gitHasForceRefspec(args)
}

func gitHasForceRefspec(args []string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, "+") {
			return true
		}
	}
	return false
}

func gitPathArguments(subcommand string, args []string) []string {
	separator := -1
	for i, arg := range args {
		if arg == "--" {
			separator = i
			break
		}
	}
	if separator >= 0 {
		return append([]string{}, args[separator+1:]...)
	}
	if subcommand != "restore" {
		return nil
	}
	var paths []string
	valueOptions := map[string]bool{"--source": true, "-s": true, "--pathspec-from-file": true}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if valueOptions[arg] {
			i++
			continue
		}
		if strings.HasPrefix(arg, "--source=") || strings.HasPrefix(arg, "--pathspec-from-file=") || strings.HasPrefix(arg, "--") || strings.HasPrefix(arg, "-") {
			continue
		}
		paths = append(paths, arg)
	}
	return paths
}

func destructiveGitCommandTargets(command string) []string {
	subcommand, args, ok := gitCommandParts(command)
	if !ok {
		return nil
	}
	paths := gitPathArguments(subcommand, args)
	if subcommand == "reset" {
		if separator := slicesIndex(args, "--"); separator >= 0 {
			paths = append(paths, args[separator+1:]...)
		} else {
			for _, arg := range args {
				if filepath.IsAbs(arg) || strings.HasPrefix(arg, ".") {
					paths = append(paths, arg)
				}
			}
		}
	}
	if subcommand == "clean" {
		for _, arg := range args {
			if arg == "--" {
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			paths = append(paths, arg)
		}
	}
	return uniqueNonEmptyStrings(paths)
}

func slicesIndex(values []string, target string) int {
	for i, value := range values {
		if value == target {
			return i
		}
	}
	return -1
}

func destructiveGitBoundaryReason(command string) string {
	if gitCommandUsesAlternateRepository(command) {
		return "destructive git command redirects repository scope; Tusker rejects it without approval"
	}
	subcommand, args, ok := gitCommandParts(command)
	if !ok {
		return ""
	}
	if subcommand == "push" && (gitHasForceFlag(args) || gitHasForceRefspec(args)) {
		var targets []string
		for _, arg := range args {
			if strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "+") || arg == "--" {
				continue
			}
			if strings.ContainsAny(arg, "*?") || arg == "--all" || arg == "--mirror" || arg == "--delete" {
				return "destructive git push has an ambiguous target; Tusker rejects it without approval"
			}
			targets = append(targets, arg)
		}
		if len(targets) < 2 {
			return "destructive git push has an ambiguous target; Tusker rejects it without approval"
		}
	}
	if (subcommand == "restore" || subcommand == "checkout") && len(gitPathArguments(subcommand, args)) == 0 && subcommand == "restore" {
		return "destructive git restore has an ambiguous target; Tusker rejects it without approval"
	}
	if subcommand == "checkout" && gitHasFlag(args, "-f", "--force") && len(gitPathArguments(subcommand, args)) == 0 {
		return "destructive git checkout has an ambiguous target; Tusker rejects it without approval"
	}
	return ""
}

func commandMentionsSecretPath(command string) bool {
	for _, field := range strings.Fields(command) {
		if approvalPathLooksSecret(strings.Trim(field, `"'`)) {
			return true
		}
	}
	return false
}

func approvalPathLooksSecret(path string) bool {
	normalized := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	if normalized == "" {
		return false
	}
	base := filepath.Base(normalized)
	if strings.HasPrefix(base, ".env") || strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") {
		return true
	}
	switch base {
	case "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "credentials", "credentials.json":
		return true
	}
	for _, segment := range []string{"/.ssh/", "/secrets/", "/secret/"} {
		if strings.Contains(normalized, segment) {
			return true
		}
	}
	return false
}

func stringListFromAny(value any) []string {
	switch typed := value.(type) {
	case []string:
		return append([]string{}, typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if value := strings.TrimSpace(stringValue(item)); value != "" {
				out = append(out, value)
			}
		}
		return out
	default:
		return nil
	}
}

func (h *codexLiveHandle) recordApprovalDecision(method string, decision codexApprovalDecision) {
	reason := strings.TrimSpace(decision.Reason)
	message := fmt.Sprintf("codex approval %s: method=%s type=%s", decision.Decision, method, decision.RequestType)
	if reason != "" {
		message += " reason=" + reason
	}
	_ = h.appendRawLogLine(message)
	if h.eventLog == nil {
		return
	}
	threadID, _, turnID, _ := h.liveState()
	payload := map[string]any{
		"project_id":          h.projectID,
		"record_id":           h.recordID,
		"item_id":             h.itemID,
		"attempt_id":          h.attemptID,
		"session_ref":         threadID,
		"turn_id":             turnID,
		"method":              method,
		"request_type":        decision.RequestType,
		"decision":            decision.Decision,
		"reason":              reason,
		"subject":             decision.Subject,
		"mutating":            decision.Mutating,
		"approval_policy":     h.policy.ApprovalPolicy,
		"thread_sandbox":      h.policy.ThreadSandbox,
		"turn_sandbox_policy": h.policy.TurnSandboxPolicy,
	}
	h.appendCriticalEvent("codex_approval_decision", payload)
}

func (h *codexLiveHandle) writeRPCResult(id string, result any) {
	_ = h.writeJSON(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (h *codexLiveHandle) writeRPCError(id string, code int, message string) {
	_ = h.writeJSON(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

type codexExtensionToolDispatch struct {
	Handled  bool
	ToolName string
	Result   any
	Error    string
	Denied   bool
}

func dispatchCodexExtensionToolRequest(method string, params json.RawMessage, policy ExtensionPolicy, notePath string) codexExtensionToolDispatch {
	if !isCodexExtensionToolCallMethod(method) {
		return codexExtensionToolDispatch{}
	}
	toolName := extractCodexExtensionToolName(params)
	if toolName == "" {
		return codexExtensionToolDispatch{Handled: true, Denied: true, Error: "extension tool request denied: missing tool name"}
	}
	dispatch := codexExtensionToolDispatch{Handled: true, ToolName: toolName}
	if !policy.Enabled {
		dispatch.Denied = true
		dispatch.Error = fmt.Sprintf("extension tool %s denied: extensions are disabled", toolName)
		return dispatch
	}
	if !extensionListAllows(policy.AllowedTools, toolName) {
		dispatch.Denied = true
		dispatch.Error = fmt.Sprintf("extension tool %s denied: not allowed by workflow", toolName)
		return dispatch
	}
	switch toolName {
	case "tusker.show_current":
		if !policy.AllowTuskerReadTools {
			dispatch.Denied = true
			dispatch.Error = "extension tool tusker.show_current denied: tusker read tools are not enabled"
			return dispatch
		}
		result, err := tuskerShowCurrentToolResult(notePath)
		if err != nil {
			dispatch.Denied = true
			dispatch.Error = "extension tool tusker.show_current failed: " + err.Error()
			return dispatch
		}
		dispatch.Result = result
		return dispatch
	default:
		dispatch.Denied = true
		dispatch.Error = fmt.Sprintf("extension tool %s denied: unsupported tool", toolName)
		return dispatch
	}
}

func isCodexExtensionToolCallMethod(method string) bool {
	normalized := strings.ToLower(strings.TrimSpace(method))
	if normalized == "" || strings.Contains(normalized, "requestuserinput") {
		return false
	}
	switch normalized {
	case "tool/call", "tools/call", "item/tool/call", "item/tools/call", "item/tool/execute", "item/tools/execute":
		return true
	default:
		return (strings.Contains(normalized, "/tool/") || strings.Contains(normalized, "/tools/")) &&
			(strings.HasSuffix(normalized, "/call") || strings.HasSuffix(normalized, "/execute"))
	}
}

func extractCodexExtensionToolName(raw json.RawMessage) string {
	var value any
	if len(raw) == 0 || json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return extractToolNameFromValue(value)
}

func extractToolNameFromValue(value any) string {
	payload, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	for _, key := range []string{"name", "toolName", "tool_name", "serverToolName", "server_tool_name"} {
		if candidate := strings.TrimSpace(stringValue(payload[key])); candidate != "" {
			return candidate
		}
	}
	for _, key := range []string{"tool", "call", "toolCall", "tool_call"} {
		switch nested := payload[key].(type) {
		case string:
			if candidate := strings.TrimSpace(nested); candidate != "" {
				return candidate
			}
		case map[string]any:
			if candidate := extractToolNameFromValue(nested); candidate != "" {
				return candidate
			}
		}
	}
	return ""
}

func tuskerShowCurrentToolResult(notePath string) (map[string]any, error) {
	if strings.TrimSpace(notePath) == "" {
		return nil, fmt.Errorf("TUSKER_NOTE_PATH is empty")
	}
	data, body, err := parseFrontmatterMustRead(notePath)
	if err != nil {
		return nil, err
	}
	item := map[string]any{
		"id":            stringField(data, "id"),
		"record_id":     stringField(data, "record_id"),
		"title":         stringField(data, "title"),
		"type":          stringField(data, "type"),
		"status":        stringField(data, "status"),
		"work_revision": intField(data, "work_revision"),
		"summary":       firstNonEmpty(stringField(data, "summary"), noteBodyExcerpt(body, 800)),
		"note_path":     notePath,
	}
	result := map[string]any{
		"name":   "tusker.show_current",
		"output": item,
	}
	if encoded, err := json.Marshal(item); err == nil {
		result["content"] = []map[string]any{{"type": "text", "text": string(encoded)}}
	}
	return result, nil
}

func dynamicToolCallResponse(result any) map[string]any {
	if payload, ok := result.(map[string]any); ok {
		if output, ok := payload["output"]; ok {
			result = output
		}
	}
	text := ""
	if result != nil {
		if raw, err := json.Marshal(result); err == nil {
			text = string(raw)
		} else {
			text = fmt.Sprint(result)
		}
	}
	return map[string]any{
		"success":      true,
		"contentItems": []map[string]any{{"type": "inputText", "text": text}},
	}
}

func noteBodyExcerpt(body string, maxLen int) string {
	body = strings.TrimSpace(body)
	if body == "" || maxLen <= 0 {
		return ""
	}
	lines := strings.Split(body, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kept = append(kept, line)
	}
	excerpt := strings.TrimSpace(strings.Join(kept, "\n"))
	if len(excerpt) <= maxLen {
		return excerpt
	}
	return strings.TrimSpace(excerpt[:maxLen])
}

func (h *codexLiveHandle) recordExtensionToolDispatch(method string, dispatch codexExtensionToolDispatch) {
	outcome := "result"
	if dispatch.Denied || dispatch.Error != "" {
		outcome = "denied"
	}
	message := fmt.Sprintf("extension tool %s: method=%s tool=%s", outcome, method, dispatch.ToolName)
	if dispatch.Error != "" {
		message += " reason=" + dispatch.Error
	}
	_ = h.appendRawLogLine(message)
	if h.eventLog == nil {
		return
	}
	h.appendCriticalEvent("extension_tool_"+outcome, map[string]any{
		"project_id": h.projectID,
		"record_id":  h.recordID,
		"item_id":    h.itemID,
		"attempt_id": h.attemptID,
		"method":     method,
		"tool":       dispatch.ToolName,
		"reason":     dispatch.Error,
	})
}

func (h *codexLiveHandle) handleNotification(method string, params json.RawMessage) {
	h.observeExecutionNotification(method, params)
	if usage := extractUsageCounters(params); usage.hasAny() {
		h.recordTurnUsage(method, time.Now().UTC().Format(time.RFC3339), usage)
	}
	switch method {
	case "turn/started":
		var payload struct {
			ThreadID string `json:"threadId"`
			Turn     struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(params, &payload) == nil {
			if payload.ThreadID != "" {
				h.setThreadID(payload.ThreadID)
			}
			if payload.Turn.ID != "" {
				h.setTurnID(payload.Turn.ID)
			}
			h.recordTurnStarted(payload.Turn.ID, time.Now().UTC().Format(time.RFC3339), map[string]any{"source": method})
		}
	case "turn/completed":
		var payload struct {
			ThreadID string `json:"threadId"`
			Turn     struct {
				ID     string `json:"id"`
				Status string `json:"status"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			} `json:"turn"`
		}
		if json.Unmarshal(params, &payload) == nil {
			reason := ""
			if payload.Turn.Error != nil {
				reason = payload.Turn.Error.Message
			}
			now := time.Now().UTC().Format(time.RFC3339)
			status := normalizedTurnStatus(payload.Turn.Status)
			h.recordTurnCompleted(payload.Turn.ID, status, reason, now)
			switch payload.Turn.Status {
			case "completed":
				go h.continueOrFinalize()
			case "interrupted":
				h.finalize(130)
			default:
				_ = h.appendRawLogLine(reason)
				h.finalize(1)
			}
		}
	}
}

// observeExecutionNotification is the app-server counterpart to JSONL replay.
// It intentionally consumes only notification facts and is safe to replay: the
// adapter deduplicates its content identity and never changes runner ownership.
func (h *codexLiveHandle) observeExecutionNotification(method string, params json.RawMessage) {
	if h.runtimeStore == nil {
		return
	}
	var payload any
	if json.Unmarshal(params, &payload) != nil {
		return
	}
	threadID, _, _, _ := h.liveState()
	if _, err := (CodexExecutionAdapter{Store: h.runtimeStore}).ObserveRunPayload(RunStatus{
		ProjectID: h.projectID, RecordID: h.recordID, ItemID: h.itemID, ActiveAttemptID: h.attemptID,
		Runner: string(RunnerCodexAppServer), SessionRef: threadID,
	}, payload, 0, "codex_app_notification:"+method); err != nil {
		_ = h.appendRawLogLine("codex execution observation rejected: " + err.Error())
	}
}

func (h *codexLiveHandle) continueOrFinalize() {
	if !h.shouldContinueTurns() {
		_, _, _, turnIndex := h.liveState()
		if h.policy.MaxTurns > 1 && turnIndex+1 >= h.policy.MaxTurns {
			_ = h.appendRawLogLine(fmt.Sprintf("max turns reached for attempt %s: completed %d/%d turns", h.attemptID, turnIndex+1, h.policy.MaxTurns))
		}
		h.finalize(0)
		return
	}
	h.resetTurnState()
	threadID, _, _, _ := h.liveState()
	turnID, err := h.turnStart(threadID, h.continuationPrompt())
	if err != nil {
		_ = h.appendRawLogLine("continuation turn failed: " + err.Error())
		h.finalize(1)
		return
	}
	h.setTurnID(turnID)
}

func (h *codexLiveHandle) shouldContinueTurns() bool {
	if h.interrupted.Load() || h.policy.MaxTurns <= 1 {
		return false
	}
	_, _, _, turnIndex := h.liveState()
	if turnIndex+1 >= h.policy.MaxTurns {
		return false
	}
	if strings.TrimSpace(h.notePath) == "" || len(h.activeStates) == 0 {
		return false
	}
	data, _, err := parseFrontmatterMustRead(h.notePath)
	if err != nil {
		_ = h.appendRawLogLine("continuation state check failed: " + err.Error())
		return false
	}
	return containsString(h.activeStates, stringField(data, "status"))
}

func (h *codexLiveHandle) continuationPrompt() string {
	_, _, _, turnIndex := h.liveState()
	return strings.TrimSpace(fmt.Sprintf(`The tracker item is still in an active state.

Continue on the same Codex thread. Do not re-plan from scratch unless the current proof changes the prior plan.

Current item:
- ID: %s
- Record: %s
- Attempt: %s
- Completed turns in this attempt: %d

Re-read the note and workspace, satisfy the task proof mode, and continue until the item is ready for review or blocked. When it is ready, use tusker done or move/propose the task to review; attempt handoff alone is not the review queue.`, h.itemID, h.recordID, h.attemptID, turnIndex+1)) + "\n"
}

func (h *codexLiveHandle) recordTurnStarted(turnID, at string, payload map[string]any) {
	_, _, currentTurnID, _ := h.liveState()
	turnID = firstNonEmpty(strings.TrimSpace(turnID), currentTurnID)
	if turnID == "" {
		return
	}
	h.setTurnID(turnID)
	h.ensureTurnIndex()
	threadID, _, _, turnIndex := h.liveState()
	if !h.appendNormalizedTurnEvent("turn_started", at, payloadWithTurn(h, turnID, payload)) {
		return
	}
	h.saveTurn(RunTurn{
		AttemptID:       h.attemptID,
		ProjectID:       h.projectID,
		RecordID:        h.recordID,
		TurnID:          turnID,
		TurnIndex:       turnIndex,
		SessionRef:      threadID,
		Status:          "running",
		StartedAt:       at,
		LastEventAt:     at,
		LeaseGeneration: h.leaseGeneration,
	})
}

func (h *codexLiveHandle) recordTurnUsage(source, at string, usage turnUsageCounters) {
	_, _, currentTurnID, _ := h.liveState()
	turnID := firstNonEmpty(usage.turnID, currentTurnID)
	if turnID == "" {
		return
	}
	h.setTurnID(turnID)
	h.ensureTurnIndex()
	threadID, _, _, turnIndex := h.liveState()
	if !h.appendNormalizedTurnEvent("turn_usage_updated", at, payloadWithTurn(h, turnID, map[string]any{
		"source":               source,
		"input_tokens":         usage.inputTokens,
		"output_tokens":        usage.outputTokens,
		"total_tokens":         usage.totalTokens,
		"input_tokens_source":  usage.inputSource,
		"output_tokens_source": usage.outputSource,
		"total_tokens_source":  usage.totalSource,
	})) {
		return
	}
	h.saveTurn(RunTurn{
		AttemptID:          h.attemptID,
		ProjectID:          h.projectID,
		RecordID:           h.recordID,
		TurnID:             turnID,
		TurnIndex:          turnIndex,
		SessionRef:         threadID,
		Status:             "running",
		InputTokens:        usage.inputTokens,
		OutputTokens:       usage.outputTokens,
		TotalTokens:        usage.totalTokens,
		InputTokensSource:  usage.inputSource,
		OutputTokensSource: usage.outputSource,
		TotalTokensSource:  usage.totalSource,
		LastEventAt:        at,
		LeaseGeneration:    h.leaseGeneration,
	})
}

func (h *codexLiveHandle) recordTurnCompleted(turnID, status, reason, at string) {
	_, _, currentTurnID, _ := h.liveState()
	turnID = firstNonEmpty(strings.TrimSpace(turnID), currentTurnID)
	if turnID == "" {
		return
	}
	h.setTurnID(turnID)
	h.ensureTurnIndex()
	threadID, _, _, turnIndex := h.liveState()
	if !h.appendNormalizedTurnEvent("turn_completed", at, payloadWithTurn(h, turnID, map[string]any{
		"status":     status,
		"last_error": reason,
	})) {
		return
	}
	h.saveTurn(RunTurn{
		AttemptID:       h.attemptID,
		ProjectID:       h.projectID,
		RecordID:        h.recordID,
		TurnID:          turnID,
		TurnIndex:       turnIndex,
		SessionRef:      threadID,
		Status:          status,
		CompletedAt:     at,
		LastEventAt:     at,
		LastError:       reason,
		LeaseGeneration: h.leaseGeneration,
	})
}

func (h *codexLiveHandle) appendNormalizedTurnEvent(kind, at string, payload map[string]any) bool {
	if h.eventLog == nil || strings.TrimSpace(h.eventSinkPath) == "" {
		return true
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["normalized_at"] = at
	return h.appendCriticalEvent(kind, payload)
}

func (h *codexLiveHandle) appendCriticalEvent(kind string, payload map[string]any) bool {
	if h.eventLog == nil || strings.TrimSpace(h.eventSinkPath) == "" {
		return true
	}
	if err := h.eventLog.Append(kind, h.attemptID, h.runner, payload); err != nil {
		h.failEventLog(err)
		return false
	}
	return true
}

func (h *codexLiveHandle) failEventLog(err error) {
	if err == nil {
		return
	}
	h.eventFailed.Store(true)
	h.failCriticalRunnerIO("critical event log failure", err)
}

func (h *codexLiveHandle) failCriticalRunnerIO(message string, err error) {
	if err == nil {
		return
	}
	h.criticalOnce.Do(func() {
		h.ioFailure.Store(int32(nativeRunnerFailureExitCode(err)))
		_ = appendNativeRunnerLog(&h.rawLogMu, &h.rawLog, h.rawLogPath, message+": "+err.Error())
		if wrote, _ := writeRunnerStatusFileIfAbsentWithOutcome(h.statusPath, nativeRunnerFailureExitCode(err), AttemptOutcomeFailed, message+": "+err.Error(), 0); wrote {
			notifyDaemonRunStatus(StartRequest{ProjectID: h.projectID, RecordID: h.recordID})
		}
		killNativeRunnerProcess(h.cmd)
		liveRegistry.Unregister(h.attemptID)
	})
}

func (h *codexLiveHandle) signalProcess(signal syscall.Signal) error {
	if h == nil || h.cmd == nil || h.cmd.Process == nil {
		return nil
	}
	pgid := h.processPGID
	if pgid <= 0 {
		childPGID, err := syscall.Getpgid(h.cmd.Process.Pid)
		if err == nil && childPGID > 0 && childPGID != processGroupID(os.Getpid()) {
			pgid = childPGID
		}
	}
	if pgid > 0 {
		return syscall.Kill(-pgid, signal)
	}
	return h.cmd.Process.Signal(signal)
}

func (h *codexLiveHandle) saveTurn(turn RunTurn) {
	if h.runtimeStore == nil {
		return
	}
	_ = h.runtimeStore.SaveTurn(turn)
}

func (h *codexLiveHandle) ensureTurnIndex() {
	_, _, _, turnIndex := h.liveState()
	if turnIndex >= 0 {
		return
	}
	if h.runtimeStore == nil {
		h.setTurnIndexIfUnset(0)
		return
	}
	index, err := h.runtimeStore.NextTurnIndex(h.projectID, h.recordID, h.attemptID)
	if err != nil {
		h.setTurnIndexIfUnset(0)
		return
	}
	h.setTurnIndexIfUnset(index)
}

func payloadWithTurn(h *codexLiveHandle, turnID string, payload map[string]any) map[string]any {
	threadID, _, _, turnIndex := h.liveState()
	out := map[string]any{
		"project_id":  h.projectID,
		"record_id":   h.recordID,
		"item_id":     h.itemID,
		"attempt_id":  h.attemptID,
		"session_ref": threadID,
		"turn_id":     turnID,
		"turn_index":  turnIndex,
	}
	for key, value := range payload {
		if key == "last_error" && strings.TrimSpace(stringValue(value)) == "" {
			continue
		}
		out[key] = value
	}
	return out
}

func normalizedTurnStatus(status string) string {
	switch strings.TrimSpace(status) {
	case "completed":
		return "completed"
	case "interrupted":
		return "interrupted"
	case "":
		return "unknown"
	default:
		return "failed"
	}
}

func (h *codexLiveHandle) finalize(exitCode int) {
	if h.cmd != nil && !h.exitObserved.Load() {
		if h.requestedExit.CompareAndSwap(0, int32(exitCode+1)) {
			stopNativeRunnerAfterResult(h.cmd, h.stdin)
		}
		return
	}
	h.doneOnce.Do(func() {
		if closeErr := closeNativeRunnerLog(&h.rawLogMu, h.rawLog); closeErr != nil {
			h.failCriticalRunnerIO("raw log close failed", closeErr)
		}
		if failed := h.ioFailure.Load(); failed != 0 {
			exitCode = int(failed)
		}
		if wrote, _ := writeRunnerStatusFileIfAbsentWithOutcome(h.statusPath, exitCode, AttemptOutcomeNone, "", 0); wrote {
			notifyDaemonRunStatus(StartRequest{ProjectID: h.projectID, RecordID: h.recordID})
		}
		liveRegistry.Unregister(h.attemptID)
	})
}

func (h *codexLiveHandle) closeRuntimeStore() {
	if h.runtimeStore != nil {
		_ = h.runtimeStore.Close()
		h.runtimeStore = nil
	}
}

func (h *codexLiveHandle) waitForExit() {
	err, drained := waitForNativeRunnerExit(h.cmd, &h.ioWG, h.stdout, h.stderr, &h.drainClosing)
	if !drained && h.requestedExit.Load() == 0 && !fileExists(h.statusPath) {
		h.failCriticalRunnerIO("output drain timed out after process exit", errors.New("runner descendant kept output pipes open"))
	}
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}
	if h.interrupted.Load() && exitCode == 0 {
		exitCode = 130
	}
	if requested := h.requestedExit.Load(); requested != 0 {
		exitCode = int(requested) - 1
	}
	h.exitObserved.Store(true)
	h.finalize(exitCode)
	reapNativeRunnerDescendants(h.cmd)
}

func (h *codexLiveHandle) appendRawLogLine(line string) error {
	err := appendNativeRunnerLog(&h.rawLogMu, &h.rawLog, h.rawLogPath, line)
	if err != nil {
		h.failCriticalRunnerIO("raw log write failed", err)
	}
	return err
}

func normalizeRequestID(raw json.RawMessage) string {
	var asString string
	if json.Unmarshal(raw, &asString) == nil {
		return asString
	}
	var asInt int64
	if json.Unmarshal(raw, &asInt) == nil {
		return strconv.FormatInt(asInt, 10)
	}
	return strings.TrimSpace(string(raw))
}

func decodeRPCError(raw json.RawMessage) string {
	var payload map[string]any
	if json.Unmarshal(raw, &payload) == nil {
		if msg := strings.TrimSpace(stringValue(payload["message"])); msg != "" {
			return msg
		}
	}
	return strings.TrimSpace(string(raw))
}

func stringValueFromRaw(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return value
	}
	return ""
}

type turnUsageCounters struct {
	inputTokens  int
	outputTokens int
	totalTokens  int
	turnID       string
	inputSource  string
	outputSource string
	totalSource  string
}

func (u turnUsageCounters) hasAny() bool {
	return normalizeTokenUsageSource(u.inputTokens, u.inputSource) != "" || normalizeTokenUsageSource(u.outputTokens, u.outputSource) != "" || normalizeTokenUsageSource(u.totalTokens, u.totalSource) != ""
}

func extractUsageCounters(raw json.RawMessage) turnUsageCounters {
	var value any
	if len(raw) == 0 {
		return turnUsageCounters{}
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return turnUsageCounters{}
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return turnUsageCounters{}
	}
	var usage turnUsageCounters
	collectUsageCounters(value, &usage)
	usage.deriveTotal()
	return usage
}

func collectUsageCounters(value any, usage *turnUsageCounters) {
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			switch normalizeUsageKey(key) {
			case "turnid":
				if usage.turnID == "" {
					usage.turnID = strings.TrimSpace(stringValue(nested))
				}
			case "inputtokens", "inputtoken", "prompttokens", "prompttoken":
				if n, ok := usageTokenNumber(nested); ok {
					usage.inputTokens, usage.inputSource = mergeTokenUsageCounter(usage.inputTokens, usage.inputSource, n, tokenUsageObserved)
				}
			case "outputtokens", "outputtoken", "completiontokens", "completiontoken":
				if n, ok := usageTokenNumber(nested); ok {
					usage.outputTokens, usage.outputSource = mergeTokenUsageCounter(usage.outputTokens, usage.outputSource, n, tokenUsageObserved)
				}
			case "totaltokens", "totaltoken":
				if n, ok := usageTokenNumber(nested); ok {
					usage.totalTokens, usage.totalSource = mergeTokenUsageCounter(usage.totalTokens, usage.totalSource, n, tokenUsageObserved)
				}
			}
			collectUsageCounters(nested, usage)
		}
	case []any:
		for _, nested := range typed {
			collectUsageCounters(nested, usage)
		}
	}
}

// usageTokenNumber rejects malformed counters rather than converting them to
// apparent observations of zero. Decimal strings and booleans are not numbers.
func usageTokenNumber(value any) (int, bool) {
	maxToken := int(^uint(0) >> 1)
	switch n := value.(type) {
	case json.Number:
		// Keep integer validity exact before float conversion can round a
		// fractional or overflowing JSON number into a plausible counter.
		exact, ok := new(big.Rat).SetString(string(n))
		if !ok || !exact.IsInt() || !exact.Num().IsInt64() {
			return 0, false
		}
		integer := exact.Num().Int64()
		if integer >= 0 && uint64(integer) <= uint64(maxToken) {
			return int(integer), true
		}
		return 0, false
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || math.Trunc(n) != n || n >= float64(maxToken) {
			return 0, false
		}
		return int(n), true
	case int:
		if n >= 0 {
			return n, true
		}
	case int64:
		if n >= 0 && uint64(n) <= uint64(maxToken) {
			return int(n), true
		}
	}
	return 0, false
}
func (u *turnUsageCounters) deriveTotal() {
	if normalizeTokenUsageSource(u.totalTokens, u.totalSource) != "" {
		return
	}
	if normalizeTokenUsageSource(u.inputTokens, u.inputSource) == "" || normalizeTokenUsageSource(u.outputTokens, u.outputSource) == "" {
		return
	}
	if u.inputTokens > int(^uint(0)>>1)-u.outputTokens {
		return
	}
	u.totalTokens = u.inputTokens + u.outputTokens
	u.totalSource = tokenUsageDerived
}

func normalizeUsageKey(key string) string {
	key = strings.ToLower(strings.TrimSpace(key))
	replacer := strings.NewReplacer("_", "", "-", "", ".", "")
	return replacer.Replace(key)
}

func appendRawLogLine(path, line string) error {
	log, err := openNativeRunnerRawLog(StartRequest{RawLogPath: path}, true)
	if err != nil {
		return err
	}
	_, writeErr := log.Write([]byte(line + "\n"))
	return errors.Join(writeErr, log.close())
}

func writeRunnerStatusFile(path string, exitCode int) error {
	return writeRunnerStatusFileWithOutcome(path, exitCode, AttemptOutcomeNone, "", 0)
}

func writeRunnerStatusFileWithOutcome(path string, exitCode int, outcome AttemptOutcome, reason string, turnsUsed int) error {
	_, err := writeRunnerStatusFileIfAbsentWithOutcome(path, exitCode, outcome, reason, turnsUsed)
	return err
}
