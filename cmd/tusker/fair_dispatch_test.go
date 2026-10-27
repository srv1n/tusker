package main

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func fairDispatchPollProject(t *testing.T, store *RuntimeStore, projectID, acronym string, tasks int) (RegisteredProject, string) {
	t.Helper()
	root := t.TempDir()
	vault := filepath.Join(root, ".tusker")
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true"}, bootstrap)
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "acronym": acronym, "title": projectID, "summary": "Fair dispatch fixture.", "v7": "true"}, newV7Epic)
	for index := 0; index < tasks; index++ {
		mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": acronym, "title": "Work", "risk": "low", "priority": "p1", "owned-paths": "src", "v7": "true"}, newV7Task)
		makeV7TaskDispatchableForTest(t, vault, acronym+"-T-"+padNumber(index+1))
	}
	if err := writeDefaultWorkflow(vault); err != nil {
		t.Fatal(err)
	}
	setDirectEmergencyProfileForAutomationTest(t, vault)
	for key, value := range map[string]any{
		"automation.enabled":                  true,
		"automation.dispatch_scope":           "all_eligible",
		"runtime.max_active_runs_per_project": 3,
	} {
		if _, err := setProjectLocalConfigWithReadback(vault, key, value); err != nil {
			t.Fatal(err)
		}
	}
	project := RegisteredProject{
		ProjectID: projectID, ProjectKey: projectID, Name: projectID,
		RepoRoot: root, VaultRoot: vault, WorkflowPath: workflowPath(vault),
		Enabled: true, Health: projectHealthHealthy,
	}
	if err := store.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	return project, vault
}

func fairDispatchTestStore(t *testing.T) *RuntimeStore {
	t.Helper()
	store, err := OpenRuntimeStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// registerFairDispatchTestProjects registers project IDs so their runs count
// toward capacity; runs of unregistered projects are ignored.
func registerFairDispatchTestProjects(t *testing.T, store *RuntimeStore, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if err := store.UpsertProject(RegisteredProject{ProjectID: id, Name: id, RepoRoot: t.TempDir(), VaultRoot: t.TempDir()}); err != nil {
			t.Fatal(err)
		}
	}
}

func fairDispatchTestRun(projectID, taskID string) RunStatus {
	return RunStatus{
		ProjectID: projectID, RecordID: taskID, ItemID: taskID,
		Runner: string(RunnerCodexExec), Lane: runLaneExecute,
		LeaseState: string(LeaseStateUnclaimed), AttemptOutcome: string(AttemptOutcomeNone),
	}
}

func fairDispatchTestCandidate(projectID, taskID, priority, resource string) daemonDispatchCandidate {
	run := fairDispatchTestRun(projectID, taskID)
	note := Note{Data: map[string]any{"id": taskID, "priority": priority}}
	if resource != "" {
		note.Data["concurrency_group"] = resource
	}
	var workflow WorkflowFile
	workflow.Data.Agents.MaxConcurrentAgents = 0
	return daemonDispatchCandidate{
		Project:  RegisteredProject{ProjectID: projectID, ProjectKey: projectID, Enabled: true},
		Workflow: workflow, Note: note, Run: run, Lane: runLaneExecute, Status: "ready",
		ProjectLimit: 4,
	}
}

func fairDispatchRecorder(order *[]string) func(context.Context, RegisteredProject, WorkflowFile, Note, RunStatus, string, string) (RunStatus, bool, bool, error) {
	return func(_ context.Context, project RegisteredProject, _ WorkflowFile, _ Note, run RunStatus, _, attemptID string) (RunStatus, bool, bool, error) {
		*order = append(*order, project.ProjectID+"/"+run.ItemID)
		run.LeaseState = string(LeaseStateClaimed)
		run.LeaseOwner = attemptID
		run.LeaseGeneration++
		run.LeaseExpiresAt = time.Now().UTC().Add(defaultRunLeaseTTL).Format(time.RFC3339)
		run.StartedAt = time.Now().UTC().Format(time.RFC3339)
		return run, true, true, nil
	}
}

func fairDispatchFindRun(t *testing.T, store *RuntimeStore, projectID, recordID string) RunStatus {
	t.Helper()
	runs, err := store.ListRuns()
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		if run.ProjectID == projectID && run.RecordID == recordID {
			return run
		}
	}
	t.Fatalf("run not found: %s/%s", projectID, recordID)
	return RunStatus{}
}

func assertFairDispatchOrder(t *testing.T, want, got []string) {
	t.Helper()
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("dispatch order=%#v, want %#v", got, want)
	}
}
