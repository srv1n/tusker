package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var serveCommandStdoutMu sync.Mutex

type serveActionBody map[string]any

func (b serveActionBody) string(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(toString(b[key])); value != "" {
			return value
		}
	}
	return ""
}

func (b serveActionBody) bool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(toString(b[key]))) {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		value, _ := b[key].(bool)
		return value
	}
}

func (b serveActionBody) csv(keys ...string) string {
	for _, key := range keys {
		if raw, ok := b[key]; ok {
			switch value := raw.(type) {
			case []any:
				var out []string
				for _, item := range value {
					out = append(out, toString(item))
				}
				return strings.Join(filterStrings(out), ",")
			case []string:
				return strings.Join(filterStrings(value), ",")
			default:
				if text := strings.TrimSpace(toString(raw)); text != "" {
					return text
				}
			}
		}
	}
	return ""
}

func serveReadActionBody(r *http.Request) (serveActionBody, error) {
	defer r.Body.Close()
	const maxActionBodyBytes = 128 * 1024
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxActionBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxActionBodyBytes {
		return nil, tuskerError(errorInvalidArg, "action body exceeds 128 KiB")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return serveActionBody{}, nil
	}
	var body serveActionBody
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, tuskerError(errorInvalidArg, "invalid JSON body: "+err.Error())
	}
	return body, nil
}

func serveBaseArgs(s *serveServer) Args {
	return Args{"vault": s.vaultPath, "repo": s.repoRoot}
}

func serveBaseArgsForBody(s *serveServer, body serveActionBody) (Args, RegisteredProject, error) {
	project, err := s.projectForSnapshot(body.string("projectId", "project_id", "project"))
	if err != nil {
		return nil, RegisteredProject{}, err
	}
	return Args{"vault": project.VaultRoot, "repo": project.RepoRoot}, project, nil
}

func serveInvokeCommand(args Args, fn func(Args) error) (output string, runErr error) {
	serveCommandStdoutMu.Lock()
	defer serveCommandStdoutMu.Unlock()

	previous := os.Stdout
	tmp, err := os.CreateTemp("", "tusker-serve-stdout-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	defer func() {
		os.Stdout = previous
		_, _ = tmp.Seek(0, 0)
		out, readErr := io.ReadAll(tmp)
		output = strings.TrimSpace(string(out))
		if readErr != nil && runErr == nil {
			runErr = readErr
		}
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		if recovered := recover(); recovered != nil {
			runErr = tuskerError(errorHookFailed, fmt.Sprintf("serve command panic: %v", recovered))
		}
	}()

	os.Stdout = tmp
	runErr = fn(args)
	return output, runErr
}

func serveCommandResult(command, output string, err error) serveActionResult {
	if err != nil {
		issue := serveErrorIssue(err)
		reason := issue.Message
		if issue.Hint != "" {
			reason += " Hint: " + issue.Hint
		}
		return serveActionResult{OK: false, Refused: true, Reason: reason, Command: command, Output: output, Issue: &issue}
	}
	reason := firstNonEmpty(firstActionableLine(output, ""), "action completed")
	return serveActionResult{OK: true, Reason: reason, Command: command, Output: output}
}

// runSessionControlResult is deliberately explicit about unsupported and
// unresolved outcomes. A successful HTTP request is not an acknowledged
// provider action; callers must inspect State/Settled before enabling the next
// control.
type runSessionControlResult struct {
	OK             bool                     `json:"ok"`
	Refused        bool                     `json:"refused,omitempty"`
	TaskID         string                   `json:"taskId"`
	ProjectID      string                   `json:"projectId"`
	Action         string                   `json:"action"`
	State          string                   `json:"state"`
	Supported      bool                     `json:"supported"`
	Pending        bool                     `json:"pending,omitempty"`
	Unknown        bool                     `json:"unknown,omitempty"`
	Settled        bool                     `json:"settled"`
	Reason         string                   `json:"reason"`
	Alternative    string                   `json:"alternative,omitempty"`
	LeaseState     string                   `json:"leaseState,omitempty"`
	LeaseStateRaw  string                   `json:"leaseStateRaw,omitempty"`
	ProcessRunning bool                     `json:"processRunning"`
	SessionRef     string                   `json:"sessionRef,omitempty"`
	Intent         *runSessionControlIntent `json:"intent,omitempty"`
}

func (s *serveServer) runActionCapability(action string, project RegisteredProject, wave Note, run RunStatus, prior *runSessionControlIntent) serveRunActionCapability {
	state, stateErr := runOperatorStateForRun(s.store, run, s.now())
	if stateErr != nil {
		return serveRunActionCapability{Action: action, Reason: stateErr.Error()}
	}
	return s.runActionCapabilityWithState(action, project, wave, run, prior, state)
}

func (s *serveServer) runActionCapabilityWithState(action string, project RegisteredProject, wave Note, run RunStatus, prior *runSessionControlIntent, state runOperatorState, contexts ...*runRecoveryReadContext) serveRunActionCapability {
	var context *runRecoveryReadContext
	if len(contexts) > 0 {
		context = contexts[0]
	}
	capability := serveRunActionCapability{Action: action, Available: true}
	switch action {
	case "say":
		route := serveSayRoute(run, state)
		capability.Available, capability.Reason = route.Available, route.Reason
		return capability
	case "answer":
		capability.Available = state.State == "waiting_on_you"
		if !capability.Available {
			capability.Reason = "Answer is available while the run is Waiting on you"
		}
		return capability
	case "continue":
		if state.State != "blocked" && state.State != "failed" && state.State != "lost" && state.State != "stopped" {
			return serveRunActionCapability{Action: action, Reason: "Continue is available for Blocked, Failed, Lost, or Stopped runs"}
		}
		_, err, reason := nativeContinuationPreflightWithContext(s.store, project, wave, run, context)
		if err != nil {
			reason = err.Error()
		}
		capability.Reason = reason
		capability.Available = reason == "" || reason == "native continuation is already queued"
	case "recover_context":
		_, err, reason := contextRecoveryPreflightWithContext(s.store, wave, run, context)
		if err != nil {
			reason = err.Error()
		}
		capability.Reason, capability.Available = reason, reason == ""
	case runSessionControlStop:
		if run.Terminal {
			capability.Reason = "run is already terminal; stop has no effect"
		}
	case "interrupt":
		if state.State != "working" && state.State != "quiet" || !runProcessGroupAlive(run) {
			capability.Reason = "Interrupt is available for Working or Quiet runs with a live owner"
		}
	case runSessionControlFresh:
		if prior != nil && prior.Action == runSessionControlStop && prior.LeaseGeneration == run.LeaseGeneration && prior.State != runSessionControlSettledState {
			capability.Reason = "start_fresh waits for the prior stop intent to settle"
		} else if !runSessionControlSettled(run) {
			capability.Reason = "start_fresh requires a settled run; stop it and wait for canonical owner/process readback"
		}
	case "reconnect":
		if !runProcessGroupAlive(run) {
			capability.Reason = "no live owner is available to reconnect"
		}
	case runSessionControlPause:
		capability.Reason = runSessionControlPauseReason(run)
	default:
		capability.Reason = "unknown run action"
	}
	if capability.Reason != "" && action != "continue" {
		capability.Available = false
	}
	return capability
}

func (s *serveServer) redriveCapability(task Note, run RunStatus) serveRunActionCapability {
	capability := serveRunActionCapability{Action: "redrive", Available: true}
	if err := refuseInvalidRunEndState(s.store, &run); err != nil {
		capability.Available, capability.Reason = false, err.Error()
	} else if refused, reason := serveRedriveRefusal(stringField(task.Data, "status"), run); refused {
		capability.Available, capability.Reason = false, reason
	}
	return capability
}

func (s *serveServer) handleRunSessionControl(w http.ResponseWriter, r *http.Request, taskID string, body serveActionBody) {
	action := strings.ToLower(strings.TrimSpace(body.string("action", "control")))
	if action == "start-fresh" {
		action = runSessionControlFresh
	}
	result := runSessionControlResult{TaskID: strings.TrimSpace(taskID), Action: action, State: "refused"}
	if action != runSessionControlPause && action != runSessionControlStop && action != runSessionControlFresh {
		result.Refused = true
		result.Reason = "run control action must be pause, stop, or start_fresh"
		serveJSON(w, http.StatusOK, result)
		return
	}
	actor, actorErr := s.serveOperatorActor(body, "serve run "+action)
	if actorErr != nil {
		result.Refused = true
		result.Reason = actorErr.Error()
		serveJSON(w, http.StatusForbidden, result)
		return
	}
	projectID := strings.TrimSpace(body.string("projectId", "project_id", "project"))
	if projectID == "" {
		projectID = strings.TrimSpace(r.URL.Query().Get("project"))
	}
	if projectID == "" {
		result.Refused = true
		result.Reason = "project query parameter is required to control a run"
		serveJSON(w, http.StatusBadRequest, result)
		return
	}
	snap, err := s.loadFreshSnapshotForProject(projectID)
	if err != nil {
		result.Refused = true
		result.Reason = "run not found in project"
		serveJSON(w, http.StatusNotFound, result)
		return
	}
	run, ok := serveFindRun(snap.runs, strings.TrimSpace(taskID))
	if !ok {
		result.Refused = true
		result.Reason = "run not found in project"
		serveJSON(w, http.StatusNotFound, result)
		return
	}
	result.TaskID = firstNonEmpty(run.ItemID, taskID)
	result.ProjectID = run.ProjectID
	result.LeaseState = serveLeaseState(run.LeaseState)
	result.LeaseStateRaw = run.LeaseState
	result.ProcessRunning = runProcessGroupAlive(run)
	if action == runSessionControlPause {
		out, status := s.applyRunPauseControl(run, result)
		serveJSON(w, status, out)
		return
	}

	intent, intentErr := loadRunSessionControlIntent(s.store, run.ProjectID, run.RecordID)
	if intentErr != nil {
		result.Refused = true
		result.Reason = "run control intent is unreadable: " + intentErr.Error()
		serveJSON(w, http.StatusInternalServerError, result)
		return
	}
	if action == runSessionControlStop {
		s.handleRunStopControl(w, run, actor, body.string("reason"), intent, result)
		return
	}
	s.handleRunFreshControl(w, run, actor, intent, result)
}

func (s *serveServer) handleRunStopControl(w http.ResponseWriter, run RunStatus, actor, reason string, prior *runSessionControlIntent, result runSessionControlResult) {
	out, status := s.applyRunStopControl(run, actor, reason, prior, result)
	if out.Intent != nil {
		s.refreshProjectRuntimeSnapshot(run.ProjectID)
	}
	serveJSON(w, status, out)
}

// applyRunPauseControl is the shared pause outcome. No runner negotiates a
// pause capability today, so both Serve and `runs pause` return the same
// refusal naming stop as the durable alternative.
func (s *serveServer) applyRunPauseControl(run RunStatus, result runSessionControlResult) (runSessionControlResult, int) {
	result.Refused = true
	result.Supported = false
	result.Alternative = runSessionControlStop
	result.Reason = s.runActionCapability(runSessionControlPause, RegisteredProject{}, Note{}, run, nil).Reason
	return result, http.StatusOK
}

// applyRunStopControl is the shared stop transition: it persists the durable
// operator intent, interrupts the exact recorded owner, and reports settlement
// readback. `runs stop` calls it through a store-bound server so the intent,
// run row, and settlement states stay identical on both surfaces. The
// returned status is the HTTP status Serve emits; CLI callers read the
// result fields instead.
func (s *serveServer) applyRunStopControl(run RunStatus, actor, reason string, prior *runSessionControlIntent, result runSessionControlResult) (runSessionControlResult, int) {
	now := time.Now().UTC()
	if capability := s.runActionCapability(runSessionControlStop, RegisteredProject{}, Note{}, run, nil); !capability.Available {
		result.Refused = true
		result.Supported = true
		result.Settled = true
		result.State = runSessionControlSettledState
		result.Reason = capability.Reason
		return result, http.StatusOK
	}
	if prior != nil && prior.Action == runSessionControlStop && prior.LeaseGeneration == run.LeaseGeneration {
		if (prior.State == runSessionControlPending || prior.State == runSessionControlUnknown) && runSessionControlSettled(run) && LeaseState(strings.TrimSpace(run.LeaseState)) == LeaseStateInterrupted {
			settled := *prior
			settled.State, settled.Reason, settled.UpdatedAt = runSessionControlSettledState, "stop acknowledged by canonical owner/process readback", now.Format(time.RFC3339Nano)
			if saved, err := saveRunSessionControlIntentIfPrior(s.store, settled, prior); err == nil && saved {
				*prior = settled
			}
		}
		if prior.State == runSessionControlPending || prior.State == runSessionControlUnknown {
			// A repeated request never sends another signal for the same owner.
			// The daemon/reconciler may settle this durable intent after restart.
			result.State, result.Pending, result.Unknown = prior.State, prior.State == runSessionControlPending, prior.State == runSessionControlUnknown
			result.Supported = true
			result.Reason = "stop remains " + prior.State + "; waiting for exact-owner settlement"
			result.Intent = prior
			return result, http.StatusOK
		}
		if prior.State == runSessionControlSettledState && runSessionControlSettled(run) {
			result.OK, result.Supported, result.Settled, result.State = true, true, true, runSessionControlSettledState
			result.Reason = "run is already stopped and settled"
			result.Intent = prior
			return result, http.StatusOK
		}
		if prior.State == runSessionControlSettledState {
			result.Refused, result.Unknown, result.Supported = true, true, true
			result.State, result.Reason, result.Intent = runSessionControlUnknown, "previous stop acknowledgement is settled but the run owner changed without a new generation", prior
			return result, http.StatusConflict
		}
	}
	reasonSuffix := ""
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		reasonSuffix = ": " + trimmed
	}
	intent := runSessionControlIntent{
		Schema: runSessionControlSchema, Action: runSessionControlStop, State: runSessionControlPending,
		ProjectID: run.ProjectID, RecordID: run.RecordID, ItemID: run.ItemID,
		Actor: actor, Reason: "operator stop requested" + reasonSuffix, LeaseGeneration: run.LeaseGeneration,
		LeaseOwner: run.LeaseOwner, AttemptID: run.ActiveAttemptID, ProcessPID: run.ProcessPID,
		ProcessPGID: run.ProcessPGID, ProcessStarted: run.ProcessStartedAt,
		CreatedAt: now.Format(time.RFC3339Nano), UpdatedAt: now.Format(time.RFC3339Nano),
	}
	saved, err := saveRunSessionControlIntentIfPrior(s.store, intent, prior)
	if err != nil {
		result.Refused = true
		result.Reason = "could not persist stop intent: " + err.Error()
		return result, http.StatusInternalServerError
	}
	if !saved {
		current, err := loadRunSessionControlIntent(s.store, run.ProjectID, run.RecordID)
		if err != nil || current == nil {
			result.Refused, result.Reason = true, "stop intent changed during request; reload the run"
			return result, http.StatusConflict
		}
		if current.Action == runSessionControlStop && current.LeaseGeneration == run.LeaseGeneration &&
			(current.State == runSessionControlPending || current.State == runSessionControlUnknown) {
			result.Supported, result.Pending, result.Unknown = true, current.State == runSessionControlPending, current.State == runSessionControlUnknown
			result.State, result.Reason, result.Intent = current.State, "stop remains "+current.State+"; waiting for exact-owner settlement", current
			return result, http.StatusOK
		}
		if current.Action == runSessionControlStop && current.LeaseGeneration == run.LeaseGeneration && current.State == runSessionControlSettledState {
			result.OK, result.Supported, result.Settled = true, true, true
			result.State, result.Reason, result.Intent = current.State, "run is already stopped and settled", current
			return result, http.StatusOK
		}
		result.Refused, result.Reason = true, "stop intent changed during request; reload the run"
		return result, http.StatusConflict
	}
	stopped, _, err := interruptRuntimeRunScoped(DefaultStateRoot(), s.store, run.ProjectID, run.RecordID)
	pendingIntent := intent
	if err != nil {
		intent.State = runSessionControlUnknown
		intent.Reason = err.Error()
		intent.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		if saved, saveErr := saveRunSessionControlIntentIfPrior(s.store, intent, &pendingIntent); saveErr != nil || !saved {
			result.Refused, result.Reason = true, "stop intent changed during interrupt; reload the run"
			return result, http.StatusConflict
		}
		result.Refused, result.Unknown, result.Supported = true, true, true
		result.State, result.Reason, result.Intent = intent.State, "stop acknowledgement is unresolved: "+err.Error(), &intent
		return result, http.StatusOK
	}
	if stopped == nil {
		intent.State, intent.Reason = runSessionControlUnknown, "stop returned without canonical run readback"
	} else {
		if reasonSuffix != "" {
			// Mirror start_fresh: the operator reason stays durable on the run
			// row while the intent Reason carries the settlement status.
			annotated := *stopped
			annotated.LastError = strings.TrimSpace(stopped.LastError) + reasonSuffix
			annotated.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			_, _ = s.store.UpsertRunIfSnapshot(*stopped, annotated)
		}
		if LeaseState(strings.TrimSpace(stopped.LeaseState)) == LeaseStateInterrupted && !runProcessGroupAlive(*stopped) {
			intent.State, intent.Reason = runSessionControlSettledState, "stop acknowledged and exact owner settled"
			result.OK, result.Settled = true, true
			result.LeaseState, result.LeaseStateRaw = serveLeaseState(stopped.LeaseState), stopped.LeaseState
			result.ProcessRunning = false
		} else {
			intent.State, intent.Reason = runSessionControlPending, "stop accepted; waiting for exact-owner settlement"
			result.Pending = true
		}
	}
	intent.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if saved, saveErr := saveRunSessionControlIntentIfPrior(s.store, intent, &pendingIntent); saveErr != nil || !saved {
		result.Refused, result.Reason = true, "stop intent changed during interrupt; reload the run"
		return result, http.StatusConflict
	}
	result.Supported, result.State, result.Intent = true, intent.State, &intent
	if result.Reason == "" {
		result.Reason = intent.Reason
	}
	return result, http.StatusOK
}

func (s *serveServer) handleRunFreshControl(w http.ResponseWriter, run RunStatus, actor string, prior *runSessionControlIntent, result runSessionControlResult) {
	out, status := s.applyRunFreshControl(run, actor, "", prior, result)
	serveJSON(w, status, out)
}

// applyRunFreshControl is the shared start_fresh transition for a settled run.
// The `runs fresh` CLI command calls it through a store-bound server so the
// queued intent, run row, session close, and supervisor decision stay
// identical on both surfaces. The returned status is the HTTP status Serve
// emits; CLI callers read the result fields instead.
func (s *serveServer) applyRunFreshControl(run RunStatus, actor, reason string, prior *runSessionControlIntent, result runSessionControlResult) (runSessionControlResult, int) {
	capability := s.runActionCapability(runSessionControlFresh, RegisteredProject{}, Note{}, run, prior)
	if !capability.Available && capability.Reason == "start_fresh waits for the prior stop intent to settle" {
		result.Refused = true
		result.Supported = true
		result.State = prior.State
		result.Pending, result.Unknown = prior.State == runSessionControlPending, prior.State == runSessionControlUnknown
		result.Reason = capability.Reason
		result.Intent = prior
		return result, http.StatusConflict
	}
	if !capability.Available {
		result.Refused = true
		result.Supported = true
		result.Reason = capability.Reason
		return result, http.StatusConflict
	}
	now := time.Now().UTC()
	expected := run
	fresh := runSessionControlFreshRun(expected, actor, now)
	reasonSuffix := ""
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		reasonSuffix = ": " + trimmed
		fresh.LastError += reasonSuffix
	}
	intent := runSessionControlIntent{
		Action: runSessionControlFresh, State: runSessionControlPending,
		ProjectID: fresh.ProjectID, RecordID: fresh.RecordID, ItemID: fresh.ItemID,
		Actor: actor, Reason: "start_fresh transition requested" + reasonSuffix, LeaseGeneration: fresh.LeaseGeneration,
		CreatedAt: now.Format(time.RFC3339Nano), UpdatedAt: now.Format(time.RFC3339Nano),
	}
	if err := saveRunSessionControlIntent(s.store, intent); err != nil {
		result.Refused = true
		result.Reason = "could not persist start_fresh intent: " + err.Error()
		return result, http.StatusInternalServerError
	}
	updated, err := s.store.UpsertRunIfSnapshot(expected, fresh)
	if err != nil {
		intent.State, intent.Reason = runSessionControlUnknown, "start_fresh transition failed: "+err.Error()
		intent.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		_ = saveRunSessionControlIntent(s.store, intent)
		result.Refused = true
		result.Unknown, result.State, result.Intent = true, intent.State, &intent
		result.Reason = intent.Reason
		return result, http.StatusConflict
	}
	if !updated {
		intent.State, intent.Reason = runSessionControlUnknown, "run changed while start_fresh was being applied"
		intent.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		_ = saveRunSessionControlIntent(s.store, intent)
		result.Refused = true
		result.Unknown, result.State, result.Intent = true, intent.State, &intent
		result.Reason = intent.Reason + "; reload before retrying"
		return result, http.StatusConflict
	}
	if strings.TrimSpace(expected.SessionRef) != "" {
		_ = s.store.MarkSessionState(expected.ProjectID, expected.SessionRef, "closed", now.Format(time.RFC3339Nano), "start_fresh requested by "+actor, false)
	}
	intent.State = runSessionControlQueued
	intent.Reason = "new native session queued after settlement"
	intent.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := saveRunSessionControlIntent(s.store, intent); err != nil {
		intent.State, intent.Reason = runSessionControlUnknown, "start_fresh queued but its intent could not be persisted: "+err.Error()
		intent.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		_ = saveRunSessionControlIntent(s.store, intent)
		result.Refused = true
		result.Unknown, result.State, result.Intent = true, intent.State, &intent
		result.Reason = intent.Reason
		return result, http.StatusInternalServerError
	}
	_, _ = s.store.SaveSupervisorDecision(SupervisorDecision{
		ProjectID: expected.ProjectID, RecordID: expected.RecordID, ItemID: expected.ItemID,
		Runner: expected.Runner, WorkRevision: expected.WorkRevision, AttemptID: expected.ActiveAttemptID,
		ParentAttemptID: expected.ActiveAttemptID, SessionRef: expected.SessionRef, ParentSessionRef: expected.SessionRef,
		Kind: string(SupervisorDecisionNewBranch), Reason: "operator start_fresh by " + actor + reasonSuffix,
		WorkspacePath: expected.WorkspacePath, LeaseState: fresh.LeaseState, ContextSignal: "operator_start_fresh",
		CreatedAt: now.Format(time.RFC3339Nano),
	})
	_ = sendDaemonControlOneWay(DefaultStateRoot(), daemonControlRequest{Command: "reconcile_project", ProjectID: fresh.ProjectID, Cause: "run_start_fresh", Changes: []daemonControlChange{{ID: fresh.RecordID, Kind: "run"}}}, 250*time.Millisecond)
	result.OK, result.Supported, result.Settled = true, true, true
	result.State, result.Reason = "queued", "start_fresh queued a new native session after the prior owner settled"
	result.LeaseState, result.LeaseStateRaw, result.ProcessRunning, result.SessionRef = serveLeaseState(fresh.LeaseState), fresh.LeaseState, false, ""
	result.Intent = &intent
	s.refreshProjectRuntimeSnapshot(fresh.ProjectID)
	return result, http.StatusOK
}

func (s *serveServer) handleAPIMutation(w http.ResponseWriter, r *http.Request, path string) bool {
	if r.Method != http.MethodPost {
		return false
	}
	trimmed := strings.Trim(path, "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) == 0 || parts[0] != "api" {
		return false
	}
	body, err := serveReadActionBody(r)
	if err != nil {
		issue := errorToIssue(err)
		serveJSON(w, http.StatusOK, serveActionResult{Refused: true, Reason: issue.Message, Issue: &issue})
		return true
	}
	if _, exists := body["projectId"]; !exists {
		if projectID := strings.TrimSpace(r.URL.Query().Get("project")); projectID != "" {
			body["projectId"] = projectID
		}
	}
	switch {
	case len(parts) == 3 && parts[1] == "runner" && parts[2] == "conformance":
		s.handleRunnerConformance(w, r, body)
	case len(parts) == 2 && parts[1] == "models":
		s.handleModelLevels(w, r, body)
	case len(parts) == 2 && parts[1] == "projects":
		s.handleProjectRegisterAction(w, body)
	case len(parts) == 4 && parts[1] == "projects" && parts[3] == "remove":
		s.handleProjectRemoveAction(w, parts[2])
	case len(parts) == 4 && parts[1] == "projects" && parts[3] == "rebind":
		s.handleProjectRebindAction(w, parts[2], body)
	case len(parts) == 4 && parts[1] == "projects" && parts[3] == "automation":
		s.handleProjectAutomationAction(w, parts[2], body)
	case len(parts) == 4 && parts[1] == "projects" && parts[3] == "visibility":
		s.handleProjectVisibilityAction(w, parts[2], body)
	case len(parts) == 4 && parts[1] == "projects" && parts[3] == "settings":
		s.handleProjectSettingsAction(w, parts[2], body)
	case len(parts) == 4 && parts[1] == "projects" && parts[3] == "icon":
		s.handleProjectIconAction(w, parts[2], body)
	case len(parts) == 3 && parts[1] == "setup" && (parts[2] == "doctor" || parts[2] == "repair"):
		s.handleSetupDoctorAction(w, body, parts[2] == "repair")
	case len(parts) == 3 && parts[1] == "processes" && parts[2] == "stop":
		s.handleProcessStop(w, body)
	case len(parts) == 4 && parts[1] == "runs" && parts[3] == "redrive":
		s.handleRunRedrive(w, r, parts[2], body)
	case len(parts) == 4 && parts[1] == "runs" && parts[3] == "say":
		s.handleRunSay(w, r, parts[2], body)
	case len(parts) == 4 && parts[1] == "runs" && parts[3] == "continue":
		s.handleRunContinue(w, r, parts[2], body)
	case len(parts) == 4 && parts[1] == "runs" && parts[3] == "recover":
		s.handleRunRecovery(w, r, parts[2], body)
	case len(parts) == 4 && parts[1] == "runs" && parts[3] == "acknowledge":
		s.handleRunAcknowledge(w, r, parts[2], body)
	case len(parts) == 4 && parts[1] == "runs" && parts[3] == "control":
		s.handleRunSessionControl(w, r, parts[2], body)
	case len(parts) == 4 && parts[1] == "runs" && (parts[3] == "pause" || parts[3] == "stop" || parts[3] == "start-fresh"):
		// Keep action-specific URLs usable for small clients while the generic
		// control endpoint remains the canonical wire contract.
		body["action"] = strings.ReplaceAll(parts[3], "-", "_")
		s.handleRunSessionControl(w, r, parts[2], body)
	case len(parts) == 4 && parts[1] == "tasks" && parts[3] == "status":
		s.handleTaskStatusAction(w, parts[2], body)
	case len(parts) == 4 && parts[1] == "tasks" && parts[3] == "route":
		s.handleTaskRouteAction(w, parts[2], body)
	case len(parts) == 4 && parts[1] == "tasks" && parts[3] == "discard":
		s.handleTaskDiscardAction(w, parts[2], body)
	case len(parts) == 4 && parts[1] == "tasks" && parts[3] == "close":
		s.handleTaskCloseAction(w, parts[2], body)
	case len(parts) == 4 && parts[1] == "tasks" && parts[3] == "land":
		s.handleLandAction(w, parts[2], body)
	case len(parts) == 4 && parts[1] == "waves" && parts[3] == "land":
		s.handleLandAction(w, parts[2], body)
	case len(parts) == 7 && parts[1] == "actions" && parts[2] == "projects" && parts[4] == "waves" && parts[6] == "start":
		s.handleWaveStartAction(w, parts[3], parts[5], body)
	case len(parts) == 7 && parts[1] == "actions" && parts[2] == "projects" && parts[4] == "waves" && parts[6] == "pause":
		s.handleWavePauseAction(w, parts[3], parts[5], body)
	case len(parts) == 7 && parts[1] == "actions" && parts[2] == "projects" && parts[4] == "waves" && parts[6] == "resume":
		s.handleWaveResumeAction(w, parts[3], parts[5], body)
	case len(parts) == 7 && parts[1] == "actions" && parts[2] == "projects" && parts[4] == "tasks" && parts[6] == "start":
		s.handleTaskStartAction(w, parts[3], parts[5], body)
	case len(parts) == 4 && parts[1] == "gates" && (parts[3] == "satisfy" || parts[3] == "waive" || parts[3] == "obsolete"):
		s.handleGateAction(w, parts[2], parts[3], body)
	case len(parts) == 4 && parts[1] == "approvals" && parts[3] == "respond":
		body["requestId"] = parts[2]
		s.handleAgentAccessApprovalResponse(w, body, parts[2], "")
	case len(parts) == 4 && parts[1] == "approvals" && (parts[3] == "allow-once" || parts[3] == "deny"):
		body["requestId"] = parts[2]
		s.handleAgentAccessApprovalResponse(w, body, parts[2], parts[3])
	case len(parts) == 2 && parts[1] == "evidence":
		s.handleEvidenceAddAction(w, body)
	case len(parts) == 3 && parts[1] == "feedback" && parts[2] == "improvements":
		s.handleFeedbackImprovementAction(w, body)
	case len(parts) == 2 && parts[1] == "feedback":
		s.handleFeedbackAddAction(w, body)
	case len(parts) == 2 && parts[1] == "messages":
		s.handleAgentMessageSend(w, body)
	case len(parts) == 4 && parts[1] == "messages" && parts[3] == "reply":
		body["replyTo"] = parts[2]
		s.handleAgentMessageSend(w, body)
	case len(parts) == 4 && parts[1] == "messages" && (parts[3] == "consume" || parts[3] == "apply"):
		s.handleAgentMessageState(w, parts[2], parts[3], body)
	case len(parts) == 3 && parts[1] == "daemon":
		s.handleDaemonAction(w, parts[2], body)
	default:
		return false
	}
	return true
}

func (s *serveServer) serveOperatorActor(body serveActionBody, operation string) (string, error) {
	// Serve is an HTTP boundary. The capability-authenticated local UI uses the
	// server's explicitly configured operator actor. A request actor, when
	// present, must normalize to that same identity.
	configured := strings.TrimSpace(s.operatorActor)
	if configured == "" {
		return "", tuskerError("SERVE_OPERATOR_REQUIRED", operation+" requires an explicitly configured operator actor", withHint("start Serve with --by <qualified-actor> or set TUSKER_SERVE_OPERATOR=<qualified-actor>"))
	}
	args := Args{"by": configured, "vault": s.vaultPath}
	if projectID := body.string("projectId", "project_id", "project"); projectID != "" {
		project, err := s.projectForSnapshot(projectID)
		if err != nil {
			return "", err
		}
		args["vault"] = firstNonEmpty(project.VaultRoot, s.vaultPath)
	}
	actor, err := resolveV7Actor(args, operation, v7ActorPolicy{})
	if err != nil {
		return "", err
	}
	if raw := body.string("actor", "by"); raw != "" {
		requested, valid := normalizeV7ProposalActor(raw)
		if !valid {
			return "", tuskerError(errorInvalidField, operation+" requires a qualified request actor")
		}
		if requested != actor {
			return "", tuskerError(errorInvalidTransition, operation+" actor does not match the configured Serve operator", withContext(map[string]any{"configured_actor": actor, "requested_actor": requested}))
		}
	}
	return actor, nil
}

func (s *serveServer) serveRequireOperator(w http.ResponseWriter, projectID, operation string) bool {
	_, err := s.serveOperatorActor(serveActionBody{"project": projectID}, operation)
	if err == nil {
		return true
	}
	status, result := serveOperatorActorResult(operation, err)
	serveJSON(w, status, result)
	return false
}

func (s *serveServer) handleProjectRegisterAction(w http.ResponseWriter, body serveActionBody) {
	if !s.serveRequireOperator(w, "", "serve projects add") {
		return
	}
	repoRoot := body.string("repoRoot", "repo_root", "repo", "path")
	if repoRoot == "" {
		serveJSON(w, http.StatusOK, serveActionResult{Refused: true, Reason: "project registration requires a repository path"})
		return
	}
	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker projects add", "", err))
		return
	}
	vaultRoot := body.string("vaultRoot", "vault_root", "vault")
	if vaultRoot == "" {
		vaultRoot = filepath.Join(absRepo, ".tusker")
	}
	absVault, err := filepath.Abs(vaultRoot)
	if err == nil {
		err = validateProjectStorageBoundary(absRepo, absVault)
	}
	if err == nil {
		_, err = loadWorkflow(absVault)
	}
	if err != nil {
		result := serveCommandResult("tusker projects add", "", err)
		serveJSON(w, http.StatusOK, result)
		return
	}
	project := newRegisteredProject(absRepo, absVault)
	project.Enabled = false
	project.Health = projectHealthDisabled
	project, created, err := s.store.RegisterProject(project)
	if err != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker projects add", "", err))
		return
	}
	if !created {
		serveJSON(w, http.StatusOK, serveActionResult{
			OK: true, ProjectID: project.ProjectID,
			Reason:  "Project already registered; using the existing registration.",
			Command: "tusker projects add",
		})
		return
	}
	go s.warmSnapshot(project.ProjectID)
	serveJSON(w, http.StatusOK, serveActionResult{
		OK: true, ProjectID: project.ProjectID,
		Reason:  "Project registered. Daemon automation is off until enabled in project settings.",
		Command: "tusker projects add",
	})
}

func (s *serveServer) handleProjectRemoveAction(w http.ResponseWriter, projectID string) {
	if !s.serveRequireOperator(w, projectID, "serve projects remove") {
		return
	}
	args := serveBaseArgs(s)
	args["id"] = strings.TrimSpace(projectID)
	args["json"] = "true"
	oldProject, _ := s.projectForSnapshot(args["id"])
	output, err := serveInvokeCommand(args, projectsRemoveCmd)
	result := serveCommandResult("tusker projects remove "+args["id"], output, err)
	result.ProjectID = args["id"]
	if err == nil {
		s.forgetProjectSnapshot(args["id"], oldProject.VaultRoot)
	}
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleProjectRebindAction(w http.ResponseWriter, projectID string, body serveActionBody) {
	if !s.serveRequireOperator(w, projectID, "serve projects rebind") {
		return
	}
	repoRoot := body.string("repoRoot", "repo_root", "repo", "path")
	if repoRoot == "" {
		serveJSON(w, http.StatusOK, serveActionResult{Refused: true, ProjectID: projectID, Reason: "project rebind requires a repository path"})
		return
	}
	vaultRoot := body.string("vaultRoot", "vault_root", "vault")
	if vaultRoot == "" {
		absRepo, err := filepath.Abs(repoRoot)
		if err != nil {
			result := serveCommandResult("tusker projects add --rebind "+projectID, "", err)
			result.ProjectID = projectID
			serveJSON(w, http.StatusOK, result)
			return
		}
		vaultRoot = filepath.Join(absRepo, ".tusker")
	}
	args := Args{
		"id":    strings.TrimSpace(projectID),
		"repo":  repoRoot,
		"vault": vaultRoot,
		"json":  "true",
	}
	if body.bool("dryRun") || body.bool("dry_run") {
		args["dry-run"] = "true"
	}
	allowDirty := body.bool("allowDirty") || body.bool("allow_dirty")
	if allowDirty {
		if strings.TrimSpace(body.string("confirm", "confirmation")) != "ALLOW DIRTY" {
			err := tuskerError(errorInvalidArg, "allowDirty requires the exact confirmation token ALLOW DIRTY", withHint("send {\"allowDirty\":true,\"confirm\":\"ALLOW DIRTY\"} only after reviewing the dirty target"))
			result := serveCommandResult("tusker projects add --rebind "+strings.TrimSpace(projectID), "", err)
			result.ProjectID = strings.TrimSpace(projectID)
			serveJSON(w, http.StatusOK, result)
			return
		}
		args["allow-dirty"] = "true"
	}
	oldProject, _ := s.projectForSnapshot(args["id"])
	output, err := serveInvokeCommand(args, projectsRebindCmd)
	result := serveCommandResult("tusker projects add --rebind "+args["id"], output, err)
	result.ProjectID = args["id"]
	if err == nil {
		s.forgetProjectSnapshot(args["id"], oldProject.VaultRoot)
		var payload struct {
			Rebind projectRebindReport `json:"rebind"`
		}
		if decodeErr := json.Unmarshal([]byte(output), &payload); decodeErr == nil && payload.Rebind.ProjectID != "" {
			result.Rebind = &payload.Rebind
		} else {
			if decodeErr == nil {
				decodeErr = fmt.Errorf("missing rebind report")
			}
			result = serveCommandResult("tusker projects add --rebind "+args["id"], output, fmt.Errorf("decode rebind response: %w", decodeErr))
			result.ProjectID = args["id"]
		}
	}
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleSetupDoctorAction(w http.ResponseWriter, body serveActionBody, apply bool) {
	project, err := s.projectForSnapshot(body.string("projectId", "project_id", "project"))
	if err != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker setup", "", err))
		return
	}
	if apply && !s.serveRequireOperator(w, project.ProjectID, "serve setup repair") {
		return
	}
	args := serveBaseArgs(s)
	args["repo"] = project.RepoRoot
	args["json"] = "true"
	command := "tusker check --only setup"
	if apply {
		command = "tusker check --only setup --fix"
	}
	output, err := serveInvokeCommand(args, func(args Args) error {
		return setupDoctorCmd(args, apply)
	})
	result := serveCommandResult(command, output, err)
	result.ProjectID = project.ProjectID
	if err == nil {
		var report setupDoctorReport
		if decodeErr := json.Unmarshal([]byte(output), &report); decodeErr == nil {
			serveJSON(w, http.StatusOK, map[string]any{
				"ok": true, "reason": result.Reason, "command": result.Command,
				"output": result.Output, "projectId": result.ProjectID, "report": report,
			})
			return
		}
	}
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleProjectAutomationAction(w http.ResponseWriter, projectID string, body serveActionBody) {
	if err := requireOwnerSession("project automation"); err != nil {
		_, result := serveOperatorActorResult("project automation", err)
		serveJSON(w, http.StatusForbidden, result)
		return
	}
	toggleActor, actorErr := s.serveOperatorActor(serveActionBody{"project": projectID}, "serve projects automation")
	if actorErr != nil {
		_, result := serveOperatorActorResult("serve projects automation", actorErr)
		serveJSON(w, http.StatusForbidden, result)
		return
	}
	raw, present := body["enabled"]
	if !present {
		serveJSON(w, http.StatusOK, serveActionResult{Refused: true, ProjectID: projectID, Reason: "project automation action requires enabled"})
		return
	}
	enabled := serveActionBody{"enabled": raw}.bool("enabled")
	loaded, err := loadRegisteredProjects(s.store, registeredProjectLoadOptions{
		MetadataOnly: !enabled,
		LoadDisabled: enabled,
		ProjectID:    projectID,
	})
	var project *RegisteredProject
	if err == nil {
		if len(loaded) == 1 {
			project = &loaded[0].Project
		}
		if project == nil {
			err = tuskerError(errorNotFound, "project not found: "+projectID)
		} else if enabled && loaded[0].LoadError != nil {
			err = loaded[0].LoadError
		}
	}
	if err == nil && enabled {
		err = validateProjectStorageBoundary(project.RepoRoot, project.VaultRoot)
	}
	toggleBefore := false
	if err == nil {
		toggleBefore, err = setProjectAutomationAudited(s.store, *project, enabled, toggleActor, "api")
	}
	if err != nil {
		result := serveCommandResult("tusker projects automation", "", err)
		result.ProjectID = projectID
		serveJSON(w, http.StatusOK, result)
		return
	}
	projects, err := loadRegisteredProjects(s.store, registeredProjectLoadOptions{MetadataOnly: true, ProjectID: projectID})
	persisted := false
	if err == nil {
		for _, loaded := range projects {
			candidate := loaded.Project
			if candidate.ProjectID == projectID {
				project = &candidate
				persisted = true
				break
			}
		}
	}
	if err != nil || !persisted || project == nil || project.Enabled != enabled {
		if err == nil {
			err = tuskerError(errorConfigInvalid, "project automation did not persist")
		}
		result := serveCommandResult("tusker projects automation", "", err)
		result.ProjectID = projectID
		serveJSON(w, http.StatusOK, result)
		return
	}
	s.invalidateProjectSnapshot(projectID)
	state := "disabled"
	if enabled {
		state = "enabled"
		go s.warmSnapshot(projectID)
	}
	report := &projectAutomationReport{
		Before: toggleBefore, After: enabled, Actor: toggleActor, Source: "api",
		Scope: ProjectAutomationScope{ProjectID: projectID},
	}
	scope, scopeErr := projectAutomationScope(s.store, *project, time.Now().UTC())
	if scopeErr != nil {
		report.ScopeUnavailable = scopeErr.Error()
	} else {
		report.Scope = scope
	}
	if audit, auditErr := s.store.ListProjectAutomationAudit(projectID); auditErr == nil && len(audit) > 0 {
		event := audit[len(audit)-1]
		report.Audit = &event
	}
	serveJSON(w, http.StatusOK, serveActionResult{
		OK: true, ProjectID: projectID, AutomationEnabled: &project.Enabled, AutomationSource: "Project runtime",
		Reason:  "Background work " + state + " for " + project.Name + " (was " + enabledWord(toggleBefore) + "; resume scope: " + scopeSummaryLine(report.Scope, scopeErr) + ")",
		Command: "tusker projects " + state, Automation: report,
	})
}

// handleProjectAutomationScope serves the read-only resume scope and audit
// trail for Background work. It never enables, arms, or mutates anything.
func (s *serveServer) handleProjectAutomationScope(w http.ResponseWriter, projectID string) {
	project, err := s.projectForSnapshot(projectID)
	if err != nil {
		serveJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	report := &projectAutomationReport{Scope: ProjectAutomationScope{ProjectID: project.ProjectID}}
	if scope, scopeErr := projectAutomationScope(s.store, project, time.Now().UTC()); scopeErr != nil {
		report.ScopeUnavailable = scopeErr.Error()
	} else {
		report.Scope = scope
	}
	if audit, auditErr := s.store.ListProjectAutomationAudit(project.ProjectID); auditErr == nil {
		report.AuditTrail = audit
		if len(audit) > 0 {
			event := audit[len(audit)-1]
			report.Audit = &event
		}
	}
	serveJSON(w, http.StatusOK, map[string]any{"ok": true, "projectId": project.ProjectID, "enabled": project.Enabled, "automation": report})
}

func (s *serveServer) handleProjectVisibilityAction(w http.ResponseWriter, projectID string, body serveActionBody) {
	if !s.serveRequireOperator(w, projectID, "serve projects visibility") {
		return
	}
	raw, present := body["visible"]
	if !present {
		serveJSON(w, http.StatusOK, serveActionResult{Refused: true, ProjectID: projectID, Reason: "project visibility action requires visible"})
		return
	}
	projects, err := loadRegisteredProjects(s.store, registeredProjectLoadOptions{MetadataOnly: true})
	if err == nil {
		matched := false
		for _, group := range groupRegisteredProjects(loadedRegisteredProjects(projects)) {
			if group.ID != projectID && !registeredProjectGroupContains(group, projectID) {
				continue
			}
			matched = true
			for _, checkout := range group.Checkouts {
				if err = s.store.SetProjectVisible(checkout.ProjectID, serveActionBody{"visible": raw}.bool("visible")); err != nil {
					break
				}
			}
			break
		}
		if !matched {
			err = tuskerError(errorNotFound, "project not found: "+projectID)
		}
	}
	if err != nil {
		result := serveCommandResult("tusker projects visibility", "", err)
		result.ProjectID = projectID
		serveJSON(w, http.StatusOK, result)
		return
	}
	serveJSON(w, http.StatusOK, serveActionResult{OK: true, ProjectID: projectID, Reason: "Project visibility updated", Command: "tusker projects visibility"})
}

func (s *serveServer) handleProjectSettingsAction(w http.ResponseWriter, projectID string, body serveActionBody) {
	if !s.serveRequireOperator(w, projectID, "serve projects settings") {
		return
	}
	loaded, err := loadRegisteredProjects(s.store, registeredProjectLoadOptions{MetadataOnly: true, LoadDisabled: true, ProjectID: projectID})
	if err != nil || len(loaded) != 1 {
		if err == nil {
			err = tuskerError(errorNotFound, "project not found: "+projectID)
		}
		serveJSON(w, http.StatusOK, serveCommandResult("tusker projects settings", "", err))
		return
	}
	project := loaded[0].Project
	key := strings.TrimSpace(body.string("key"))
	type settingUpdate struct {
		key   string
		value any
	}
	var updates []settingUpdate
	if key != "" {
		rawValue, present := body["value"]
		if !present {
			serveJSON(w, http.StatusOK, serveActionResult{Refused: true, ProjectID: projectID, Reason: "setting value is required"})
			return
		}
		updates = append(updates, settingUpdate{key: key, value: rawValue})
	} else {
		for field := range body {
			if field != "workspaceMode" && field != "maxActiveRunsPerProject" {
				serveJSON(w, http.StatusOK, serveActionResult{Refused: true, ProjectID: projectID, Reason: "unsupported project setting: " + field})
				return
			}
		}
		mode := body.string("workspaceMode")
		if mode != "" {
			updates = append(updates, settingUpdate{key: "workspace.strategy", value: mode})
		}
		if limit := body.string("maxActiveRunsPerProject"); limit != "" {
			updates = append(updates, settingUpdate{key: "runtime.max_active_runs_per_project", value: limit})
		}
	}
	if len(updates) == 0 {
		serveJSON(w, http.StatusOK, serveActionResult{Refused: true, ProjectID: projectID, Reason: "no supported setting supplied"})
		return
	}
	// Validate and normalize every supplied setting before performing any
	// write so a refusal leaves all persisted settings unchanged. This is
	// validation-failure safety, not a claim of crash-atomic multi-setting
	// persistence.
	type validatedSetting struct {
		key   string
		value any
	}
	validated := make([]validatedSetting, 0, len(updates))
	for _, update := range updates {
		validator, ok := serveProjectSettingValidators[update.key]
		if !ok {
			serveJSON(w, http.StatusOK, serveActionResult{Refused: true, ProjectID: projectID, Reason: "unsupported project setting: " + update.key})
			return
		}
		value, validationErr := validator(update.value)
		if validationErr != nil {
			serveJSON(w, http.StatusOK, serveActionResult{Refused: true, ProjectID: projectID, Reason: validationErr.Error()})
			return
		}
		validated = append(validated, validatedSetting{key: update.key, value: value})
	}
	for _, update := range validated {
		if _, err = setProjectLocalConfigWithReadback(project.VaultRoot, update.key, update.value); err != nil {
			break
		}
	}
	result := serveCommandResult("tusker projects settings", "", err)
	result.ProjectID = projectID
	serveJSON(w, http.StatusOK, result)
}

// handleProjectIconAction stores or clears an operator-uploaded project icon.
// The upload is keyed by the logical project group so every checkout shares it,
// and it outranks repository discovery when the icon endpoint serves a read.
func (s *serveServer) handleProjectIconAction(w http.ResponseWriter, projectID string, body serveActionBody) {
	project, err := s.projectForSnapshot(projectID)
	if err != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker projects icon", "", err))
		return
	}
	if _, err := s.serveOperatorActor(serveActionBody{"project": project.ProjectID}, "serve projects icon"); err != nil {
		_, result := serveOperatorActorResult("tusker projects icon", err)
		serveJSON(w, http.StatusOK, result)
		return
	}
	result := saveProjectIcon(s.projectIconGroupKey(projectID), projectID, body)
	serveJSON(w, http.StatusOK, result)
}

func saveProjectIcon(key, projectID string, body serveActionBody) serveActionResult {
	if body.bool("clear") {
		err := clearStoredProjectIcon(key)
		result := serveCommandResult("tusker projects icon", "", err)
		result.ProjectID = projectID
		return result
	}
	raw := strings.TrimSpace(body.string("data"))
	if raw == "" {
		return serveActionResult{Refused: true, ProjectID: projectID, Reason: "icon data is required"}
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(data) == 0 || len(data) > maxProjectIconBytes {
		return serveActionResult{Refused: true, ProjectID: projectID, Reason: "icon data must be a base64 image under 512 KiB"}
	}
	ext, _, ok := projectIconUploadType(data, strings.ToLower(strings.TrimSpace(body.string("mime"))))
	if !ok {
		return serveActionResult{Refused: true, ProjectID: projectID, Reason: "icon must be a PNG, JPEG, GIF, WebP, ICO, or SVG image"}
	}
	path := projectIconStorePath(key)
	if err = os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		err = clearStoredProjectIcon(key)
	}
	if err == nil {
		err = os.WriteFile(path+ext, data, 0o600)
	}
	result := serveCommandResult("tusker projects icon", "", err)
	if result.OK {
		result.Reason = "Project icon updated"
	}
	result.ProjectID = projectID
	return result
}

var serveProjectSettingValidators = map[string]func(any) (any, error){
	"workspace.strategy": func(raw any) (any, error) {
		value := strings.TrimSpace(toString(raw))
		if !validWorkspaceStrategy(value) {
			return nil, fmt.Errorf("invalid workspace mode")
		}
		return value, nil
	},
	"runtime.max_active_runs_per_project": func(raw any) (any, error) {
		// JSON numbers decode as float64. Integer-valued numbers are
		// accepted; fractional values are rejected before persistence.
		if number, ok := raw.(float64); ok {
			if number != float64(int(number)) || number < 1 {
				return nil, fmt.Errorf("concurrency must be a positive integer")
			}
			return int(number), nil
		}
		value, err := strconv.Atoi(strings.TrimSpace(toString(raw)))
		if err != nil || value < 1 {
			return nil, fmt.Errorf("concurrency must be a positive integer")
		}
		return value, nil
	},
	checkSilenceSettingKey: serveSilenceMinutes("check silence limit"),
	agentSilenceSettingKey: serveSilenceMinutes("agent silence flag"),
	"tier": func(raw any) (any, error) {
		value, err := strconv.Atoi(strings.TrimSpace(toString(raw)))
		if err != nil || value < 1 || value > 5 {
			return nil, fmt.Errorf("tier must be between 1 and 5")
		}
		return value, nil
	},
	"automation.enabled_runners": func(raw any) (any, error) {
		if text, ok := raw.(string); ok && strings.Contains(text, ",") {
			raw = strings.Split(text, ",")
		}
		values := normalizeList(raw)
		if len(values) == 0 {
			return nil, fmt.Errorf("enabled runners must not be empty")
		}
		return values, nil
	},
}

// serveSilenceMinutes accepts a whole number of minutes from 1 to one day.
func serveSilenceMinutes(label string) func(any) (any, error) {
	return func(raw any) (any, error) {
		value, err := strconv.Atoi(strings.TrimSpace(toString(raw)))
		if err != nil || value < 1 || value > 1440 {
			return nil, fmt.Errorf("%s must be a whole number of minutes from 1 to 1440", label)
		}
		return value, nil
	}
}

func (s *serveServer) handleTaskStatusAction(w http.ResponseWriter, taskID string, body serveActionBody) {
	status := strings.ToLower(firstNonEmpty(body.string("status"), body.string("to")))
	if status == "" {
		result := serveActionResult{Refused: true, Reason: "task status action requires status"}
		serveJSON(w, http.StatusOK, result)
		return
	}
	args, project, projectErr := serveBaseArgsForBody(s, body)
	if projectErr != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker status", "", projectErr))
		return
	}
	actor, actorErr := s.serveOperatorActor(body, "serve status")
	if actorErr != nil {
		statusCode, result := serveOperatorActorResult("tusker status", actorErr)
		serveJSON(w, statusCode, result)
		return
	}
	args["id"] = strings.ToUpper(strings.TrimSpace(taskID))
	args["status"] = status
	args["reason"] = firstNonEmpty(body.string("reason"), "operator action from serve")
	args["by"] = actor
	if body.bool("force") {
		args["force"] = "true"
	}
	output, err := serveInvokeCommand(args, statusV7Cmd)
	result := serveCommandResult("tusker status "+args["id"]+" "+status, output, err)
	result.TaskID = args["id"]
	s.invalidateProjectSnapshot(project.ProjectID)
	s.decorateTaskActionResultForProject(&result, args["id"], project.ProjectID)
	serveJSON(w, http.StatusOK, result)
}

// handleTaskRouteAction changes only future dispatch resolution. Active runs
// retain their recorded identity in the runtime store.
func (s *serveServer) handleTaskRouteAction(w http.ResponseWriter, taskID string, body serveActionBody) {
	_, project, err := serveBaseArgsForBody(s, body)
	if err != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker task route", "", err))
		return
	}
	actor, err := s.serveOperatorActor(body, "serve task route")
	if err != nil {
		status, result := serveOperatorActorResult("tusker task route", err)
		serveJSON(w, status, result)
		return
	}
	baseRevision := body.string("revision", "stateRevision")
	if baseRevision == "" {
		serveJSON(w, http.StatusUnprocessableEntity, serveActionResult{Refused: true, Reason: "task route update requires the current revision"})
		return
	}
	taskID = strings.ToUpper(strings.TrimSpace(taskID))
	note, err := resolveV7Note(project.VaultRoot, taskID, "task")
	if err != nil {
		serveJSON(w, http.StatusNotFound, serveCommandResult("tusker task route", "", err))
		return
	}
	loaded, err := loadProjectContents(s.store, project, false)
	if err != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker task route", "", err))
		return
	}
	wfFile := loaded.Workflow
	data := cloneMap(note.Data)
	setLevel := func(key, field string) error {
		raw, present := body[key]
		if !present {
			return nil
		}
		value := strings.ToLower(strings.TrimSpace(toString(raw)))
		if raw == nil || value == "" {
			if field == "work_level" {
				data[field] = "" // Explicitly unclassified; do not restore legacy defaults.
			} else {
				delete(data, field)
			}
			return nil
		}
		if !validModelLevel(value) {
			return tuskerError(errorInvalidArg, key+" must be light, standard, or demanding")
		}
		data[field] = value
		return nil
	}
	setProfile := func(key, field, lane string) error {
		raw, present := body[key]
		if !present {
			return nil
		}
		value := strings.TrimSpace(toString(raw))
		if raw == nil || value == "" {
			delete(data, field)
			return nil
		}
		candidate := Note{Data: map[string]any{field: value}}
		if _, err := resolveRunnerProfileForNote(candidate, wfFile.Data, lane); err != nil {
			return err
		}
		data[field] = value
		return nil
	}
	err = setLevel("workLevel", "work_level")
	if err == nil {
		err = setLevel("reviewLevel", "review_level")
	}
	if err == nil {
		classificationChanged := stringField(data, "work_level") != stringField(note.Data, "work_level") || stringField(data, "review_level") != stringField(note.Data, "review_level")
		previousReason := strings.TrimSpace(stringField(note.Data, "review_reason"))
		reason := previousReason
		if _, present := body["reviewReason"]; present {
			reason = strings.TrimSpace(body.string("reviewReason"))
		}
		workLevel, _, _ := modelLevelForNote(Note{Data: data}, runLaneExecute)
		reviewLevel := stringField(data, "review_level")
		if reviewLevel != "" && reviewLevel != workLevel {
			if (classificationChanged || reason != previousReason) && reason == "" {
				err = tuskerError(errorInvalidArg, "reviewReason is required when overriding the work tier for review")
			} else if reason != "" {
				data["review_reason"] = reason
			}
		} else {
			delete(data, "review_reason")
		}
	}
	if err == nil {
		err = setProfile("executeProfile", "execute_profile", runLaneExecute)
	}
	if err == nil {
		err = setProfile("reviewProfile", "review_profile", runLaneReview)
	}
	if err != nil {
		serveJSON(w, http.StatusUnprocessableEntity, serveCommandResult("tusker task route", "", err))
		return
	}
	data["updated_at"] = time.Now().UTC().Format(time.RFC3339)
	data["updated_by"] = actor
	if _, err := saveV7DocumentCAS(note.AbsolutePath, data, note.Body, v7FrontmatterOrder["task"], baseRevision); err != nil {
		serveJSON(w, http.StatusConflict, serveCommandResult("tusker task route", "", err))
		return
	}
	if err := emitV7Event(project.VaultRoot, taskID, "task", "route_updated", actor, map[string]any{"work_level": data["work_level"], "review_level": data["review_level"], "review_reason": data["review_reason"], "execute_profile": data["execute_profile"], "review_profile": data["review_profile"]}); err != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker task route", "", err))
		return
	}
	s.invalidateProjectSnapshot(project.ProjectID)
	serveJSON(w, http.StatusOK, serveActionResult{OK: true, Reason: "task route saved for future dispatch", TaskID: taskID, Command: "tusker task route"})
}

func (s *serveServer) handleTaskDiscardAction(w http.ResponseWriter, taskID string, body serveActionBody) {
	args, project, projectErr := serveBaseArgsForBody(s, body)
	if projectErr != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker stop --cancel", "", projectErr))
		return
	}
	args["id"] = strings.ToUpper(strings.TrimSpace(taskID))
	impact, err := v7DiscardImpactForTask(project.VaultRoot, args["id"])
	if err != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker stop "+args["id"]+" --cancel --dry-run", "", err))
		return
	}
	servedImpact := serveDiscardImpactFromV7(impact)
	if body.bool("dryRun") || body.bool("dry_run") {
		serveJSON(w, http.StatusOK, serveActionResult{
			OK: true, Reason: "discard impact calculated", TaskID: args["id"], Discard: &servedImpact,
		})
		return
	}
	actor, actorErr := s.serveOperatorActor(body, "serve discard")
	if actorErr != nil {
		statusCode, result := serveOperatorActorResult("tusker stop --cancel", actorErr)
		serveJSON(w, statusCode, result)
		return
	}
	args["reason"] = body.string("reason")
	args["dependents"] = body.string("dependents")
	args["by"] = actor
	output, err := serveInvokeCommand(args, discardV7Cmd)
	result := serveCommandResult("tusker stop "+args["id"]+" --cancel", output, err)
	result.TaskID = args["id"]
	result.Discard = &servedImpact
	s.invalidateProjectSnapshot(project.ProjectID)
	s.decorateTaskActionResultForProject(&result, args["id"], project.ProjectID)
	serveJSON(w, http.StatusOK, result)
}

func serveDiscardImpactFromV7(impact v7DiscardImpact) serveDiscardImpact {
	convert := func(rows []v7DiscardDependent) []serveDiscardDependent {
		out := make([]serveDiscardDependent, 0, len(rows))
		for _, row := range rows {
			out = append(out, serveDiscardDependent{ID: row.ID, Title: row.Title, Status: row.Status})
		}
		return out
	}
	return serveDiscardImpact{
		TaskID: impact.TaskID, Title: impact.Title, Status: impact.Status,
		DirectDependents: convert(impact.DirectDependents), CascadeDependents: convert(impact.CascadeDependents),
		OpenGates: append([]string{}, impact.OpenGates...), RequiresResolution: impact.RequiresResolution,
		PreservesHistory: impact.PreservesHistory,
	}
}

func (s *serveServer) handleTaskCloseAction(w http.ResponseWriter, taskID string, body serveActionBody) {
	args, project, projectErr := serveBaseArgsForBody(s, body)
	if projectErr != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker done", "", projectErr))
		return
	}
	actor, actorErr := s.serveOperatorActor(body, "serve close")
	if actorErr != nil {
		status, result := serveOperatorActorResult("tusker done", actorErr)
		serveJSON(w, status, result)
		return
	}
	args["id"] = strings.ToUpper(strings.TrimSpace(taskID))
	args["reason"] = firstNonEmpty(body.string("reason"), "accepted from serve")
	args["by"] = actor
	if body.bool("force") {
		args["force"] = "true"
	}
	output, err := serveInvokeCommand(args, closeV7Cmd)
	result := serveCommandResult("tusker done "+args["id"], output, err)
	result.TaskID = args["id"]
	s.invalidateProjectSnapshot(project.ProjectID)
	s.decorateTaskActionResultForProject(&result, args["id"], project.ProjectID)
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleLandAction(w http.ResponseWriter, target string, body serveActionBody) {
	target = strings.ToUpper(strings.TrimSpace(target))
	args, project, projectErr := serveBaseArgsForBody(s, body)
	if projectErr != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker land", "", projectErr))
		return
	}
	actor, actorErr := s.serveOperatorActor(body, "serve land")
	if actorErr != nil {
		status, result := serveOperatorActorResult("tusker land", actorErr)
		serveJSON(w, status, result)
		return
	}
	args["_pos0"] = target
	args["by"] = actor
	if from := body.string("from", "branch", "source"); from != "" {
		args["from"] = from
	}
	if branch := body.string("branch"); branch != "" && !v7WaveIDPattern.MatchString(target) {
		args["branch"] = branch
	}
	output, err := serveInvokeCommand(args, landV7Cmd)
	result := serveCommandResult("tusker land "+target, output, err)
	result.TaskID = target
	s.invalidateProjectSnapshot(project.ProjectID)
	if v7TaskIDPattern.MatchString(target) {
		s.decorateTaskActionResultForProject(&result, target, project.ProjectID)
	}
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleGateAction(w http.ResponseWriter, gateID, action string, body serveActionBody) {
	args, project, projectErr := serveBaseArgsForBody(s, body)
	if projectErr != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker gate", "", projectErr))
		return
	}
	gateID = strings.ToUpper(strings.TrimSpace(gateID))
	if expected := body.string("materialRevision", "material_revision"); expected != "" {
		gate, gateErr := resolveV7Note(project.VaultRoot, gateID, "gate")
		if gateErr != nil || expected != stringField(gate.Data, "state_rev") {
			serveJSON(w, http.StatusOK, serveCommandResult("tusker gate "+action+" "+gateID, "", tuskerError("GATE_MATERIAL_STALE", gateID+": gate material changed; reload and review the current action")))
			return
		}
	}
	actor, actorErr := s.serveOperatorActor(body, "serve gate "+action)
	if actorErr != nil {
		status, result := serveOperatorActorResult("tusker gate", actorErr)
		serveJSON(w, status, result)
		return
	}
	args["_pos0"] = action
	args["id"] = gateID
	args["by"] = actor
	if reason := body.string("reason"); reason != "" {
		args["reason"] = reason
	}
	if evidence := body.string("evidence"); evidence != "" {
		args["evidence"] = evidence
	}
	if refs := body.csv("evidenceRefs", "evidence_refs", "evidence-refs", "evidenceRef", "evidence_ref"); refs != "" {
		args["evidence-refs"] = refs
	}
	if body.bool("force") {
		args["force"] = "true"
	}
	output, err := serveInvokeCommand(args, gateV7Cmd)
	result := serveCommandResult("tusker gate "+action+" "+args["id"], output, err)
	result.GateID = args["id"]
	s.invalidateProjectSnapshot(project.ProjectID)
	if gate := s.findGateDetailForProject(args["id"], project.ProjectID); gate != nil {
		result.Gate = gate
		taskIDParts := append([]string{body.string("taskId", "task_id", "task")}, gate.Blocks...)
		taskID := firstNonEmpty(taskIDParts...)
		s.decorateTaskActionResultForProject(&result, taskID, project.ProjectID)
	}
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleEvidenceAddAction(w http.ResponseWriter, body serveActionBody) {
	taskID := strings.ToUpper(firstNonEmpty(body.string("taskId", "task_id", "id"), body.string("task")))
	args, project, projectErr := serveBaseArgsForBody(s, body)
	if projectErr != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker evidence add", "", projectErr))
		return
	}
	actor, actorErr := s.serveOperatorActor(body, "serve evidence add")
	if actorErr != nil {
		status, result := serveOperatorActorResult("tusker evidence add", actorErr)
		serveJSON(w, status, result)
		return
	}
	args["id"] = taskID
	args["by"] = actor
	for _, pair := range []struct{ arg, key string }{
		{"kind", "kind"},
		{"summary", "summary"},
		{"command", "command"},
		{"result", "result"},
		{"path", "path"},
		{"external-url", "externalUrl"},
		{"external-url", "external_url"},
		{"status", "status"},
		{"redaction-note", "redactionNote"},
		{"redaction-note", "redaction_note"},
		{"evidence-id", "evidenceId"},
		{"evidence-id", "evidence_id"},
		{"by", "actor"},
	} {
		if value := body.string(pair.key); value != "" {
			args[pair.arg] = value
		}
	}
	if covers := body.csv("covers"); covers != "" {
		args["covers"] = covers
	}
	for _, key := range []string{"link-only", "allow-self-check", "redacted"} {
		bodyKey := strings.ReplaceAll(key, "-", "")
		if body.bool(key) || body.bool(bodyKey) || body.bool(strings.ReplaceAll(key, "-", "_")) {
			args[key] = "true"
		}
	}
	output, err := serveInvokeCommand(args, evidenceV7AddCmd)
	result := serveCommandResult("tusker evidence add "+taskID, output, err)
	result.TaskID = taskID
	result.EvidenceID = firstNonEmpty(args["evidence-id"], serveEvidenceIDFromOutput(output))
	s.invalidateProjectSnapshot(project.ProjectID)
	if result.EvidenceID != "" {
		if evidence := s.findEvidenceDocForProject(result.EvidenceID, project.ProjectID); evidence != nil {
			result.Evidence = evidence
			result.EvidenceID = evidence.ID
		}
	}
	s.decorateTaskActionResultForProject(&result, taskID, project.ProjectID)
	serveJSON(w, http.StatusOK, result)
}

// serveOperatorActorResult keeps all high-risk Serve mutations fail-closed
// when Serve was started without explicit human operator provenance.
func serveOperatorActorResult(command string, err error) (status int, result serveActionResult) {
	status = http.StatusOK
	if serveErrorIssue(err).Code == "SERVE_OPERATOR_REQUIRED" {
		status = http.StatusPreconditionFailed
	}
	return status, serveCommandResult(command, "", err)
}

func (s *serveServer) handleFeedbackAddAction(w http.ResponseWriter, body serveActionBody) {
	args, project, projectErr := serveBaseArgsForBody(s, body)
	if projectErr != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("tusker feedback add", "", projectErr))
		return
	}
	if !s.serveRequireOperator(w, project.ProjectID, "serve feedback add") {
		return
	}
	args["_pos0"] = "add"
	for _, key := range []string{"context", "friction", "product-idea", "productIdea", "impact", "related", "theme", "priority-hint", "priorityHint", "affected-command", "affectedCommand", "dedupe-key", "dedupeKey", "actor", "slug", "date"} {
		if value := body.string(key); value != "" {
			args[serveFeedbackArgName(key)] = value
		}
	}
	for _, key := range []string{"allow-long", "allowLong", "allow-progress-report", "allowProgressReport", "allow-duplicate", "allowDuplicate"} {
		if body.bool(key) {
			args[serveFeedbackArgName(key)] = "true"
		}
	}
	output, err := serveInvokeCommand(args, feedbackV7Cmd)
	result := serveCommandResult("tusker feedback add", output, err)
	result.FeedbackPath = serveFeedbackPathFromOutput(output)
	s.invalidateProjectSnapshot(project.ProjectID)
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleDaemonAction(w http.ResponseWriter, action string, body serveActionBody) {
	if err := requireOwnerSession("daemon " + action); err != nil {
		_, result := serveOperatorActorResult("daemon "+action, err)
		serveJSON(w, http.StatusForbidden, result)
		return
	}
	if !s.serveRequireOperator(w, "", "serve daemon "+action) {
		return
	}
	var (
		command string
		fn      func(Args) error
		args    = serveBaseArgs(s)
	)
	args["json"] = "true"
	switch action {
	case "start":
		s.handleDaemonStartAction(w, body)
		return
	case "stop":
		command, fn = "tusker daemon stop", daemonStopCmd
		if body.bool("drain") {
			args["drain"] = "true"
		}
	case "resume":
		command, fn = "tusker daemon status --resume", daemonResumeCmd
	case "limits":
		command, fn = "tusker daemon status --limit", daemonLimitsCmd
		if limit := firstNonEmpty(body.string("maxActiveRuns", "max_active_runs"), body.string("limit")); limit != "" {
			args["max-active-runs"] = limit
		}
		for _, mapping := range []struct {
			arg  string
			keys []string
		}{
			{arg: "disk-pressure-enabled", keys: []string{"diskPressureEnabled", "disk_pressure_enabled"}},
			{arg: "disk-pressure-min-free-bytes", keys: []string{"diskPressureMinFreeBytes", "disk_pressure_min_free_bytes"}},
			{arg: "disk-pressure-min-free-percent", keys: []string{"diskPressureMinFreePercent", "disk_pressure_min_free_percent"}},
		} {
			if value := body.string(mapping.keys...); value != "" {
				args[mapping.arg] = value
			}
		}
	default:
		result := serveActionResult{Refused: true, Reason: "unknown daemon action: " + action}
		serveJSON(w, http.StatusOK, result)
		return
	}
	output, err := serveInvokeCommand(args, fn)
	result := serveCommandResult(command, output, err)
	if status := s.currentDaemonStatus(); status != nil {
		result.Daemon = status
	}
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleDaemonStartAction(w http.ResponseWriter, body serveActionBody) {
	if readDaemonLiveness(DefaultStateRoot(), time.Now().UTC()).Alive {
		result := serveActionResult{OK: true, Reason: "daemon is already running", Command: "tusker daemon run"}
		if status := s.currentDaemonStatus(); status != nil {
			result.Daemon = status
		}
		serveJSON(w, http.StatusOK, result)
		return
	}
	args := serveBaseArgs(s)
	if body.bool("once") {
		args["once"] = "true"
	}
	setLastDaemonStartError(nil)
	done := make(chan error, 1)
	go func() {
		err := daemonRunCmd(args)
		// The HTTP response may already have been sent as "start requested"; record
		// the failure so the next daemon-status read still surfaces it.
		setLastDaemonStartError(err)
		if err != nil {
			log.Printf("tusker serve: daemon start failed: %v", err)
		}
		done <- err
	}()
	select {
	case err := <-done:
		result := serveCommandResult("tusker daemon run", "", err)
		serveJSON(w, http.StatusOK, result)
	case <-time.After(250 * time.Millisecond):
		result := serveActionResult{OK: true, Reason: "daemon start requested", Command: "tusker daemon run"}
		serveJSON(w, http.StatusOK, result)
	}
}

// lastDaemonStartErrorValue holds the most recent failure from a serve-triggered
// `tusker daemon run` so daemon status can explain why the daemon is down.
var lastDaemonStartErrorValue atomic.Pointer[string]

func setLastDaemonStartError(err error) {
	if err == nil {
		lastDaemonStartErrorValue.Store(nil)
		return
	}
	msg := err.Error()
	lastDaemonStartErrorValue.Store(&msg)
}

func lastDaemonStartError() string {
	if msg := lastDaemonStartErrorValue.Load(); msg != nil {
		return *msg
	}
	return ""
}

func (s *serveServer) decorateTaskActionResultForProject(result *serveActionResult, taskID, projectID string) {
	if taskID == "" {
		return
	}
	snap, err := s.loadFreshSnapshotForProject(projectID)
	if err != nil {
		return
	}
	task, ok := snap.notesByID[taskID]
	if !ok || serveNoteKind(task) != "task" {
		return
	}
	detail := s.taskDetailFor(snap, task)
	result.Task = &detail
	result.CanonicalStatus = detail.RawStatus
}

func (s *serveServer) currentDaemonStatus() *serveDaemonStatus {
	snap, err := s.loadSnapshot()
	if err != nil {
		return nil
	}
	return s.daemonStatusFromSnapshot(snap)
}

func (s *serveServer) findGateDetailForProject(id, projectID string) *serveGateDetail {
	snap, err := s.loadFreshSnapshotForProject(projectID)
	if err != nil {
		return nil
	}
	for _, gate := range snap.gates {
		if stringField(gate.Data, "id") == id {
			detail := serveGateDetailFromNote(gate)
			return &detail
		}
	}
	return nil
}

func (s *serveServer) findEvidenceDocForProject(id, projectID string) *serveEvidenceDoc {
	snap, err := s.loadFreshSnapshotForProject(projectID)
	if err != nil {
		return nil
	}
	for _, evidence := range snap.evidence {
		if stringField(evidence.Data, "id") == id {
			doc := serveEvidenceDocFromNote(evidence)
			return &doc
		}
	}
	return nil
}

func serveEvidenceIDFromOutput(output string) string {
	fields := strings.Fields(output)
	for i, field := range fields {
		if strings.EqualFold(field, "evidence") && i+1 < len(fields) {
			return strings.Trim(fields[i+1], ":,")
		}
	}
	return ""
}

func serveFeedbackPathFromOutput(output string) string {
	output = strings.TrimSpace(output)
	if strings.HasPrefix(output, "Wrote feedback note ") {
		return strings.TrimSpace(strings.TrimPrefix(output, "Wrote feedback note "))
	}
	return ""
}

func serveFeedbackArgName(key string) string {
	key = strings.ReplaceAll(key, "_", "-")
	switch key {
	case "productIdea":
		return "product-idea"
	case "priorityHint":
		return "priority-hint"
	case "affectedCommand":
		return "affected-command"
	case "dedupeKey":
		return "dedupe-key"
	case "allowLong":
		return "allow-long"
	case "allowProgressReport":
		return "allow-progress-report"
	case "allowDuplicate":
		return "allow-duplicate"
	default:
		return key
	}
}

func (s *serveServer) handleGates(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	taskFilter := strings.TrimSpace(r.URL.Query().Get("task"))
	out := []serveGateDetail{}
	for _, gate := range snap.gates {
		if taskFilter != "" && !serveGateBlocksTask(gate, taskFilter) {
			continue
		}
		out = append(out, serveGateDetailFromNote(gate))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	serveJSON(w, http.StatusOK, out)
}

func (s *serveServer) handleGate(w http.ResponseWriter, r *http.Request, id string) {
	snap, err := s.loadSnapshotForRequest(r)
	if err == nil {
		for _, gate := range snap.gates {
			if stringField(gate.Data, "id") == strings.TrimSpace(id) {
				detail := serveGateDetailFromNote(gate)
				serveJSON(w, http.StatusOK, &detail)
				return
			}
		}
	}
	serveJSON(w, http.StatusNotFound, map[string]any{"error": "gate not found"})
}

func (s *serveServer) handleEvidence(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	taskFilter := strings.TrimSpace(r.URL.Query().Get("task"))
	out := []serveEvidenceDoc{}
	for _, evidence := range snap.evidence {
		if taskFilter != "" && stringField(evidence.Data, "task") != taskFilter && !serveEvidenceCoversTask(evidence, taskFilter) {
			continue
		}
		out = append(out, serveEvidenceDocFromNote(evidence))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	serveJSON(w, http.StatusOK, out)
}

func (s *serveServer) handleEvidenceDoc(w http.ResponseWriter, r *http.Request, id string) {
	snap, err := s.loadSnapshotForRequest(r)
	if err == nil {
		for _, evidence := range snap.evidence {
			if stringField(evidence.Data, "id") == strings.TrimSpace(id) {
				doc := serveEvidenceDocFromNote(evidence)
				serveJSON(w, http.StatusOK, &doc)
				return
			}
		}
	}
	serveJSON(w, http.StatusNotFound, map[string]any{"error": "evidence not found"})
}

func (s *serveServer) handleDecisions(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	epicFilter := strings.TrimSpace(r.URL.Query().Get("epic"))
	out := []serveDecisionDoc{}
	for _, decision := range snap.decisions {
		if epicFilter != "" && stringField(decision.Data, "epic") != epicFilter {
			continue
		}
		out = append(out, serveDecisionDocFromNote(decision))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	serveJSON(w, http.StatusOK, out)
}

func (s *serveServer) handleDecision(w http.ResponseWriter, r *http.Request, id string) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	for _, decision := range snap.decisions {
		if stringField(decision.Data, "id") == strings.TrimSpace(id) {
			serveJSON(w, http.StatusOK, serveDecisionDocFromNote(decision))
			return
		}
	}
	serveJSON(w, http.StatusNotFound, map[string]any{"error": "decision not found"})
}

func (s *serveServer) handleFeedback(w http.ResponseWriter, r *http.Request) {
	project, err := s.projectForSnapshot(strings.TrimSpace(r.URL.Query().Get("project")))
	if err != nil {
		serveJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	if r.URL.Query().Get("improvements") == "true" {
		items, err := listFeedbackImprovements(project.VaultRoot, project.RepoRoot)
		if err != nil {
			serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		serveJSON(w, http.StatusOK, items)
		return
	}
	records, err := feedbackRecordsForVault(project.VaultRoot, project.RepoRoot, time.Time{})
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	out := []serveFeedbackDoc{}
	for _, record := range records {
		out = append(out, serveFeedbackDocFromRecord(record))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RelativePath > out[j].RelativePath })
	serveJSON(w, http.StatusOK, out)
}

func (s *serveServer) handleFeedbackDoc(w http.ResponseWriter, r *http.Request, ref string) {
	ref = strings.TrimPrefix(strings.TrimSpace(ref), "/")
	project, err := s.projectForSnapshot(strings.TrimSpace(r.URL.Query().Get("project")))
	if err != nil {
		serveJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	records, err := feedbackRecordsForVault(project.VaultRoot, project.RepoRoot, time.Time{})
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	for _, record := range records {
		if record.RelativePath == ref || filepath.Base(record.RelativePath) == ref {
			serveJSON(w, http.StatusOK, serveFeedbackDocFromRecord(record))
			return
		}
	}
	serveJSON(w, http.StatusNotFound, map[string]any{"error": "feedback not found"})
}

func (s *serveServer) handleAttempts(w http.ResponseWriter, r *http.Request) {
	taskID := strings.TrimSpace(r.URL.Query().Get("task"))
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	out := []serveAttemptDetail{}
	for _, run := range snap.runs {
		if taskID != "" && run.ItemID != taskID && run.RecordID != taskID {
			continue
		}
		attempts, truncated, attemptsErr := s.store.ListAttemptsForRunPage(run.ProjectID, run.RecordID, 200)
		if attemptsErr != nil {
			serveJSON(w, http.StatusInternalServerError, map[string]any{"error": attemptsErr.Error()})
			return
		}
		if truncated {
			w.Header().Set("X-Tusker-Truncated", "true")
		}
		for _, attempt := range attempts {
			detail, detailErr := s.serveAttemptDetailChecked(run, attempt)
			if detailErr != nil {
				serveJSON(w, http.StatusInternalServerError, map[string]any{"error": detailErr.Error()})
				return
			}
			out = append(out, detail)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt > out[j].StartedAt })
	serveJSON(w, http.StatusOK, out)
}

func (s *serveServer) handleAttempt(w http.ResponseWriter, r *http.Request, id string) {
	id = strings.TrimSpace(id)
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	for _, run := range snap.runs {
		attempts, attemptsErr := s.store.ListAttemptsForRun(run.ProjectID, run.RecordID)
		if attemptsErr != nil {
			serveJSON(w, http.StatusInternalServerError, map[string]any{"error": attemptsErr.Error()})
			return
		}
		for _, attempt := range attempts {
			if attempt.AttemptID == id {
				detail, detailErr := s.serveAttemptDetailChecked(run, attempt)
				if detailErr != nil {
					serveJSON(w, http.StatusInternalServerError, map[string]any{"error": detailErr.Error()})
					return
				}
				serveJSON(w, http.StatusOK, detail)
				return
			}
		}
	}
	serveJSON(w, http.StatusNotFound, map[string]any{"error": "attempt not found"})
}

func (s *serveServer) serveAttemptDetailChecked(run RunStatus, attempt RunAttempt) (serveAttemptDetail, error) {
	turns, _, err := s.store.ListTurnsForAttemptPage(attempt.AttemptID, 200)
	if err != nil {
		return serveAttemptDetail{}, err
	}
	// A historical attempt must never display the active attempt's messages.
	activityRun := run
	activityRun.ActiveAttemptID = attempt.AttemptID
	activityRun.EventSinkPath, activityRun.RawLogPath = attempt.EventSinkPath, attempt.RawLogPath
	return serveAttemptDetail{
		ID:             attempt.AttemptID,
		TaskID:         firstNonEmpty(attempt.ItemID, run.ItemID, attempt.RecordID),
		ProjectID:      attempt.ProjectID,
		Runner:         attempt.Runner,
		Lane:           serveLane(firstNonEmpty(attempt.Lane, run.Lane)),
		Outcome:        s.serveAttemptOutcome(run, attempt),
		StartedAt:      attempt.StartedAt,
		FinishedAt:     attempt.FinishedAt,
		DurationSec:    serveDurationSec(attempt.StartedAt, firstNonEmpty(attempt.FinishedAt, run.UpdatedAt), s.now()),
		WorkspacePath:  attempt.WorkspacePath,
		BranchName:     attempt.BranchName,
		PullRequestURL: attempt.PullRequestURL,
		PromptPath:     attempt.PromptPath,
		EventSinkPath:  attempt.EventSinkPath,
		RawLogPath:     attempt.RawLogPath,
		StatusPath:     attempt.StatusPath,
		LastError:      attempt.LastError,
		LogsSummary:    attempt.LogsSummary,
		FinalSummary:   attempt.FinalSummary,
		Turns:          turns,
		Events:         serveRunEvents(activityRun, []RunAttempt{attempt}),
	}, nil
}

func serveGateDetailFromNote(gate Note) serveGateDetail {
	base := serveGateFromNote(gate)
	status := stringField(gate.Data, "status")
	reason := firstNonEmpty(stringField(gate.Data, "waive_reason"), stringField(gate.Data, "obsolete_reason"))
	title := stringField(gate.Data, "title")
	return serveGateDetail{
		serveGate:           base,
		Title:               title,
		Status:              status,
		Blocking:            boolField(gate.Data, "blocking"),
		Blocks:              serveGateBlockIDs(gate),
		Reason:              reason,
		UpdatedAt:           stringField(gate.Data, "updated_at"),
		Body:                gate.Body,
		Action:              firstNonEmpty(stringField(gate.Data, "action"), sectionContent(gate.Body, "## Action"), title),
		WhyAgentCannot:      firstNonEmpty(stringField(gate.Data, "why_agent_cannot"), sectionContent(gate.Body, "## Why agent cannot do this")),
		CompletionCondition: firstNonEmpty(stringField(gate.Data, "verification"), sectionContent(gate.Body, "## Verification")),
		HumanOwned:          serveHumanOwner(stringField(gate.Data, "owner")),
	}
}

func serveEvidenceDocFromNote(evidence Note) serveEvidenceDoc {
	id := stringField(evidence.Data, "id")
	return serveEvidenceDoc{
		ID:            id,
		TaskID:        stringField(evidence.Data, "task"),
		Title:         firstNonEmpty(stringField(evidence.Data, "title"), id),
		Kind:          firstNonEmpty(stringField(evidence.Data, "evidence_kind"), stringField(evidence.Data, "kind")),
		Status:        stringField(evidence.Data, "status"),
		Covers:        normalizeList(evidence.Data["covers"]),
		ArtifactPaths: normalizeList(evidence.Data["artifact_paths"]),
		CreatedBy:     stringField(evidence.Data, "created_by"),
		CreatedAt:     stringField(evidence.Data, "created_at"),
		AcceptedBy:    stringField(evidence.Data, "accepted_by"),
		AcceptedAt:    stringField(evidence.Data, "accepted_at"),
		Summary:       strings.TrimSpace(sectionContent(evidence.Body, "## Summary")),
		RelativePath:  evidence.RelativePath,
	}
}

func serveDecisionDocFromNote(decision Note) serveDecisionDoc {
	return serveDecisionDoc{
		ID:           stringField(decision.Data, "id"),
		Title:        stringField(decision.Data, "title"),
		EpicID:       stringField(decision.Data, "epic"),
		Status:       stringField(decision.Data, "status"),
		Decision:     firstNonEmpty(stringField(decision.Data, "decision"), sectionContent(decision.Body, "## Decision")),
		DecidedBy:    stringField(decision.Data, "decided_by"),
		DecidedAt:    stringField(decision.Data, "decided_at"),
		WorkStreams:  serveBullets(sectionContent(decision.Body, "## Work streams")),
		RelativePath: decision.RelativePath,
	}
}

func serveFeedbackDocFromRecord(record feedbackRecord) serveFeedbackDoc {
	return serveFeedbackDoc{
		ID:              filepath.Base(record.RelativePath),
		Date:            record.Date,
		Actor:           record.Actor,
		Slug:            record.Slug,
		RelativePath:    record.RelativePath,
		Context:         record.Fields["context"],
		Friction:        record.Fields["friction"],
		ProductIdea:     record.Fields["product-idea"],
		Impact:          record.Fields["impact"],
		Related:         splitFeedbackList(record.Fields["related"]),
		Theme:           record.Theme,
		PriorityHint:    record.PriorityHint,
		AffectedCommand: record.AffectedCommand,
		Fields:          record.Fields,
		Issues:          record.Issues,
	}
}

// serveAcknowledgeReason is the retirement reason recorded when an operator
// clears a settled failed run from the serve attention surface. It mirrors
// `tusker runs retire --reason <text>` so the CLI and UI leave the same trail.
const serveAcknowledgeReason = "acknowledged from serve UI"

// handleRunAcknowledge clears a settled failed run from the attention surface by
// retiring the runtime row through retireRuntimeRun — the same transition as
// `tusker runs retire`. It refuses (409) while the run is still executing or
// holding a live lease, so an operator can never acknowledge away a run that is
// still doing work; the caller must interrupt it first.
func (s *serveServer) handleRunAcknowledge(w http.ResponseWriter, r *http.Request, taskID string, body serveActionBody) {
	actor, actorErr := s.serveOperatorActor(body, "serve run acknowledge")
	if actorErr != nil {
		status, result := serveOperatorActorResult("tusker runs acknowledge", actorErr)
		result.TaskID = strings.TrimSpace(taskID)
		serveJSON(w, status, result)
		return
	}
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	taskID = strings.TrimSpace(taskID)
	run, ok := serveFindRun(snap.runs, taskID)
	if !ok {
		serveJSON(w, http.StatusNotFound, serveActionResult{Refused: true, TaskID: taskID, Reason: "no run found for this task"})
		return
	}
	if refused, reason := serveAcknowledgeRefusal(run, s.now()); refused {
		serveJSON(w, http.StatusConflict, serveActionResult{Refused: true, TaskID: firstNonEmpty(run.ItemID, taskID), ProjectID: snap.projectID, Reason: reason})
		return
	}
	if _, err := retireRuntimeRun(s.store, DefaultStateRoot(), run, actor, serveAcknowledgeReason, s.now(), false); err != nil {
		// retireRuntimeRun re-checks the live-heartbeat guard; surface a late
		// refusal as a conflict rather than a 500 so the card can be restored.
		issue := errorToIssue(err)
		reason := issue.Message
		if issue.Hint != "" {
			reason += " Hint: " + issue.Hint
		}
		serveJSON(w, http.StatusConflict, serveActionResult{Refused: true, TaskID: firstNonEmpty(run.ItemID, taskID), ProjectID: snap.projectID, Reason: reason})
		return
	}
	s.refreshProjectRuntimeSnapshot(snap.projectID)
	serveJSON(w, http.StatusOK, serveActionResult{
		OK:        true,
		TaskID:    firstNonEmpty(run.ItemID, taskID),
		ProjectID: snap.projectID,
		Reason:    "run acknowledged and retired",
	})
}

// serveAcknowledgeRefusal reports whether a run is too live to acknowledge. A
// running/claimed lease or a verified-live process must be interrupted first;
// only a settled row can be retired from under the operator.
func serveAcknowledgeRefusal(run RunStatus, now time.Time) (bool, string) {
	if runProcessGroupAlive(run) {
		return true, "run is still executing; interrupt it before acknowledging"
	}
	if !run.Terminal {
		switch LeaseState(strings.TrimSpace(run.LeaseState)) {
		case LeaseStateClaimed, LeaseStateRunning:
			return true, "run is still leased and active; interrupt it before acknowledging"
		}
	}
	if runHasFreshLiveHeartbeat(run, now) {
		return true, "run has a fresh heartbeat and a verified-live process; interrupt it before acknowledging"
	}
	return false, ""
}

// serveRunRetired reports whether a run has already been retired — via the CLI
// `tusker runs retire`, the serve acknowledge action, or the daemon's canonical
// terminal retirement, all of which route through retireRuntimeRun. That
// function is the single writer of the "retired by <actor>: <reason>" LastError
// on a terminal row, so the prefix is the reliable retirement marker. A retired
// run is cleared from the attention (needs) surface and the runs list.
func serveRunRetired(run RunStatus) bool {
	return run.Terminal && strings.HasPrefix(strings.TrimSpace(run.LastError), "retired by ")
}

// Each item is an independent revision-checked mutation, so one stale proposal
// does not discard successful decisions in a batch. No execution is dispatched.
func (s *serveServer) handleFeedbackImprovementAction(w http.ResponseWriter, body serveActionBody) {
	_, project, err := serveBaseArgsForBody(s, body)
	if err != nil {
		serveJSON(w, http.StatusOK, serveCommandResult("feedback improvement", "", err))
		return
	}
	actor, actorErr := s.serveOperatorActor(body, "serve feedback improvement")
	if actorErr != nil {
		status, result := serveOperatorActorResult("feedback improvement", actorErr)
		serveJSON(w, status, result)
		return
	}
	raw, err := json.Marshal(body["proposal"])
	var p feedbackImprovement
	if err == nil {
		err = json.Unmarshal(raw, &p)
	}
	if err == nil {
		_, err = writeFeedbackImprovement(project.VaultRoot, project.RepoRoot, body.string("id"), p, actor)
	}
	if err == nil {
		s.invalidateProjectSnapshot(project.ProjectID)
	}
	serveJSON(w, http.StatusOK, serveCommandResult("feedback improvement", "", err))
}
