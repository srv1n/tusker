package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTaskAuthoredMaterialScopeExcludesReferenceSpecs(t *testing.T) {
	note := Note{Data: map[string]any{
		"owned_paths":       []string{"owned"},
		"generated_outputs": []string{"generated/out.txt"},
		"knowledge_nodes":   []string{".tusker/knowledge/domain.md"},
		"spec_refs":         []string{".tusker/specs/governing.md"},
	}}
	scope, err := taskAuthoredMaterialScope(note)
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, []string{".tusker/knowledge/domain.md", "generated/out.txt", "owned"}, scope, "authored commit scope")
}

func workSessionFixture(t *testing.T, count int) (string, RegisteredProject) {
	t.Helper()
	vault := automationTestVault(t)
	for i := 0; i < count; i++ {
		mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": fmt.Sprintf("Work %d", i+1), "risk": "low", "priority": "p0", "owned-paths": "src", "v7": "true"}, newV7Task)
		id := fmt.Sprintf("APP-T-%04d", i+1)
		makeV7TaskDispatchableForTest(t, vault, id)
		setAutomationV7TaskFields(t, vault, id, map[string]any{"owned_paths": []string{"owned/" + id}})
	}
	initializeOrchestrationGitRepo(t, filepath.Dir(vault))
	project := registerAutomationTestProject(t, vault)
	configPath := managedTuskerConfigPath(vault)
	config, err := readText(configPath)
	if err != nil {
		t.Fatal(err)
	}
	config = strings.Replace(config, "mutation_mode: single_user_local", "mutation_mode: control_branch", 1)
	if err := writeText(configPath, config); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(vault), "tusker.yaml")); !os.IsNotExist(err) {
		t.Fatalf("work-session fixture created legacy root config: %v", err)
	}
	return vault, project
}

func startWorkSessionTest(t *testing.T, vault, id, owner string) error {
	t.Helper()
	var err error
	captureStdout(t, func() { err = workSessionStartCmd(Args{"vault": vault, "id": id, "by": owner, "source": "codex"}) })
	return err
}

func configureWorkSessionMaterialScope(t *testing.T, vault string) {
	t.Helper()
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"work_revision": 1, "owned_paths": []string{"owned"}})
	owned := filepath.Join(filepath.Dir(vault), "owned")
	if err := os.MkdirAll(owned, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(owned, "implementation.go"), []byte("package owned\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := gitFactOutput(filepath.Dir(vault), "add", "owned/implementation.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitFactOutput(filepath.Dir(vault), "commit", "-m", "seed owned implementation"); err != nil {
		t.Fatal(err)
	}
}

func workSessionErrorCode(err error) string {
	if issue, ok := err.(*TuskerError); ok {
		return issue.Code
	}
	return ""
}

func TestWorkSessionCurrentWorkspaceRepairsEmptyUnclaimedWorkspace(t *testing.T) {
	vault, project := workSessionFixture(t, 1)
	t.Chdir(project.RepoRoot)
	t.Setenv("CODEX_THREAD_ID", "implementation-conversation")
	t.Setenv("TUSKER_ATTEMPT_ID", "")
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertRunPreservingLease(RunStatus{
		ProjectID: project.ProjectID, RecordID: "APP-T-0001", ItemID: "APP-T-0001",
		Runner: string(RunnerCodexExec), Lane: runLaneExecute, LeaseState: string(LeaseStateUnclaimed),
	}); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	captureStdout(t, func() {
		if err := workSessionStartCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "agent:implementer", "source": "codex", "current-workspace": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	store, err = OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.FindRunScoped(project.ProjectID, "APP-T-0001")
	if err != nil || run == nil || run.WorkspacePath != project.RepoRoot || run.LeaseState != string(LeaseStateClaimed) {
		t.Fatalf("current workspace claim did not repair stale path: run=%#v err=%v", run, err)
	}
	identity, err := store.RunIdentity(project.ProjectID, "APP-T-0001")
	if err != nil || identity == nil || identity.WorkspacePath != project.RepoRoot {
		t.Fatalf("claim did not bind exact workspace identity: identity=%#v err=%v", identity, err)
	}
}

func TestWorkSessionPreservingLeaseKeepsWorkspace(t *testing.T) {
	store, err := OpenRuntimeStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, test := range []struct {
		name  string
		lease string
		path  string
	}{
		{name: "empty incoming path", lease: string(LeaseStateUnclaimed), path: ""},
		{name: "active holder", lease: string(LeaseStateClaimed), path: "/another/workspace"},
	} {
		t.Run(test.name, func(t *testing.T) {
			run := RunStatus{ProjectID: "project", RecordID: test.name, ItemID: test.name,
				Runner: string(RunnerCodexExec), Lane: runLaneExecute,
				LeaseState: test.lease, WorkspacePath: "/held/workspace"}
			if err := store.UpsertRunPreservingLease(run); err != nil {
				t.Fatal(err)
			}
			run.WorkspacePath = test.path
			if err := store.UpsertRunPreservingLease(run); err != nil {
				t.Fatal(err)
			}
			stored, err := store.FindRunScoped(run.ProjectID, run.RecordID)
			if err != nil || stored == nil || stored.WorkspacePath != "/held/workspace" {
				t.Fatalf("workspace changed under %s lease: run=%#v err=%v", test.lease, stored, err)
			}
		})
	}
}

func TestWorkSessionInteractiveStartWithAutomationDisabled(t *testing.T) {
	slowTest(t)
	vault := automationTestVault(t)
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Manual work", "risk": "low", "priority": "p0", "owned-paths": "src", "v7": "true"}, newV7Task)
	makeV7TaskDispatchableForTest(t, vault, "APP-T-0001")
	initializeOrchestrationGitRepo(t, filepath.Dir(vault))
	project := registerAutomationTestProject(t, vault)
	if _, err := setProjectLocalConfigWithReadback(vault, "automation.enabled", false); err != nil {
		t.Fatal(err)
	}
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	project.Enabled, project.Health = false, projectHealthDisabled
	if err := store.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	output := captureStdout(t, func() {
		if err := workSessionStartCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "agent:codex", "source": "codex"}); err != nil {
			t.Fatal(err)
		}
	})
	var packet workSessionPacket
	if err := json.Unmarshal([]byte(output), &packet); err != nil {
		t.Fatal(err)
	}
	store, err = OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.FindRun("APP-T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if run == nil || run.LeaseOwner != "agent:codex" || !run.HandRun {
		t.Fatalf("interactive work start did not create a hand-owned lease: %#v", run)
	}
	auth, err := store.LatestRunAuthorization(project.ProjectID, "APP-T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if auth == nil || auth.ProjectAutomationEnabled || auth.Source != "codex" {
		t.Fatalf("interactive work start widened automation authority: %#v", auth)
	}
	identity, err := store.RunIdentity(project.ProjectID, "APP-T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if identity == nil || identity.Branch == "" || identity.Head == "" || identity.WorkspacePath != run.WorkspacePath {
		t.Fatalf("interactive work start did not bind source identity atomically: %#v", identity)
	}
	if packet.Branch != identity.Branch || packet.Head != identity.Head || !strings.Contains(packet.Packet, "# APP-T-0001 agent packet") {
		t.Fatalf("returned packet was not bound to atomic identity: packet=%#v identity=%#v", packet, identity)
	}
	statusOutput := captureStdout(t, func() {
		if err := workSessionStatusCmd(Args{"id": "APP-T-0001"}); err != nil {
			t.Fatal(err)
		}
	})
	var status workSessionPacket
	if err := json.Unmarshal([]byte(statusOutput), &status); err != nil {
		t.Fatal(err)
	}
	if status.Branch != identity.Branch || status.Head != identity.Head || status.Authorization == nil || status.Authorization.Source != "codex" || !strings.Contains(status.Next, "tusker start APP-T-0001") {
		t.Fatalf("status lost session identity or next action: %#v", status)
	}
	attempts, err := store.ListAttemptsForRun(project.ProjectID, "APP-T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 1 || attempts[0].WorkRevision != run.WorkRevision || attempts[0].BranchName != identity.Branch {
		t.Fatalf("interactive work start attempt binding = %#v", attempts)
	}
}

func TestWorkSessionUnregisteredRepoSupportsAgentReviewPath(t *testing.T) {
	vault := automationTestVault(t)
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Manual unregistered work", "risk": "low", "priority": "p0", "owned-paths": "src", "v7": "true"}, newV7Task)
	makeV7TaskDispatchableForTest(t, vault, "APP-T-0001")
	initializeOrchestrationGitRepo(t, filepath.Dir(vault))

	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:sarav"); err != nil {
		t.Fatal(err)
	}
	if err := statusV7Cmd(Args{"vault": vault, "id": "APP-T-0001", "status": "review", "by": "agent:sarav", "local": "true", "quiet": "true"}); err != nil {
		t.Fatal(err)
	}
	data, _, err := parseFrontmatterMustRead(filepath.Join(vault, "work", "tasks", "APP-T-0001.md"))
	if err != nil {
		t.Fatal(err)
	}
	if stringField(data, "status") != "review" {
		t.Fatalf("agent review path status = %q", stringField(data, "status"))
	}
}

func TestWorkSessionRejectsDaemonImpersonationAndRetiresOnce(t *testing.T) {
	store, run := ownershipStoreFixture(t, "APP-T-WORK-0001")
	defer store.Close()
	if err := workSessionStartCmd(Args{"id": run.RecordID, "by": "agent:codex", "source": "daemon_auto"}); err == nil || !strings.Contains(err.Error(), "source") {
		t.Fatalf("daemon impersonation must be refused, got %v", err)
	}
	service := newRunOwnershipService(store)
	claimed, err := service.claimWithAuthorization(run, "agent:codex", RunAuthorization{Source: "codex", Actor: "agent:codex"})
	if err != nil || !claimed.Claimed {
		t.Fatalf("claim: %#v %v", claimed, err)
	}
	if _, err := service.finish(run.RecordID, "agent:codex", AttemptOutcomeFailed, "", "", "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.finish(run.RecordID, "agent:codex", AttemptOutcomeFailed, "", "", "again"); err == nil {
		t.Fatal("second terminal mutation must fail its owner CAS")
	}
}

func TestWorkSessionIdentityWriteFailureRollsBackClaim(t *testing.T) {
	store, run := ownershipStoreFixture(t, "APP-T-WORK-ROLLBACK")
	defer store.Close()
	if _, err := store.db.Exec(`CREATE TRIGGER reject_work_identity BEFORE INSERT ON run_identity_metadata
		BEGIN SELECT RAISE(ABORT, 'identity refused'); END`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 25, 12, 0, 0, 0, time.UTC)
	identity := RunIdentityMetadata{
		ProjectID: run.ProjectID, RecordID: run.RecordID, RepoRoot: "/tmp/repo",
		WorkspacePath: "/tmp/repo/new-workspace", WorkspaceMode: string(WorkspaceStrategyCopy),
		Runner: run.Runner, Branch: "task/" + run.RecordID, Head: strings.Repeat("a", 40),
	}
	attempt := RunAttempt{
		AttemptID: "work-rollback", ProjectID: run.ProjectID, RecordID: run.RecordID,
		ItemID: run.ItemID, Runner: run.Runner, Lane: run.Lane, WorkRevision: run.WorkRevision,
		WorkspacePath: identity.WorkspacePath, BranchName: identity.Branch,
	}
	refused, err := store.claimRunLeaseWithWorkSessionAttempt(
		run, "agent:codex", 1, defaultRunLeaseTTL, now,
		RuntimeLeaseClaimPrecondition{ExpectedLeaseState: LeaseStateUnclaimed, ExpectedWorkRevision: run.WorkRevision + 1},
		RunAuthorization{Source: "codex", Actor: "agent:codex", Trigger: "work_start"}, attempt, identity,
	)
	if err != nil || refused {
		t.Fatalf("stale claim must be refused: claimed=%v err=%v", refused, err)
	}
	if stored, err := store.FindRun(run.RecordID); err != nil || stored == nil || stored.WorkspacePath != run.WorkspacePath {
		t.Fatalf("refused claim changed historical workspace: run=%#v err=%v", stored, err)
	}
	claimed, err := store.claimRunLeaseWithWorkSessionAttempt(
		run, "agent:codex", 1, defaultRunLeaseTTL, now,
		RuntimeLeaseClaimPrecondition{
			ExpectedLeaseState: LeaseStateUnclaimed, ExpectedLeaseGeneration: 0,
			ExpectedWorkRevision: run.WorkRevision,
		},
		RunAuthorization{Source: "codex", Actor: "agent:codex", Trigger: "work_start"},
		attempt, identity,
	)
	if err == nil || claimed {
		t.Fatalf("identity failure must refuse the whole claim: claimed=%v err=%v", claimed, err)
	}
	latest, findErr := store.FindRun(run.RecordID)
	if findErr != nil {
		t.Fatal(findErr)
	}
	if latest == nil || LeaseState(latest.LeaseState) != LeaseStateUnclaimed || latest.LeaseOwner != "" || latest.ActiveAttemptID != "" || latest.WorkspacePath != run.WorkspacePath {
		t.Fatalf("failed identity write left a claimed run: %#v", latest)
	}
	if auth, authErr := store.LatestRunAuthorization(run.ProjectID, run.RecordID); authErr != nil || auth != nil {
		t.Fatalf("failed identity write left authorization: %#v err=%v", auth, authErr)
	}
	if attempts, attemptsErr := store.ListAttemptsForRun(run.ProjectID, run.RecordID); attemptsErr != nil || len(attempts) != 0 {
		t.Fatalf("failed identity write left attempt: %#v err=%v", attempts, attemptsErr)
	}
	if stored, identityErr := store.RunIdentity(run.ProjectID, run.RecordID); identityErr != nil || stored != nil {
		t.Fatalf("failed identity write left source binding: %#v err=%v", stored, identityErr)
	}
}

func TestWorkSessionClaimRecordsExecutionInClaimTransaction(t *testing.T) {
	store, run := ownershipStoreFixture(t, "APP-T-WORK-EXEC")
	child := run
	child.RecordID, child.ItemID = "APP-T-WORK-EXEC-REVIEW", "APP-T-WORK-EXEC-REVIEW"
	if err := store.UpsertRun(child); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	claim := func(run RunStatus, attemptID, parentAttemptID string) {
		t.Helper()
		identity := RunIdentityMetadata{ProjectID: run.ProjectID, RecordID: run.RecordID, RepoRoot: "/tmp/repo", WorkspacePath: "/tmp/repo", WorkspaceMode: string(WorkspaceStrategyCopy), Runner: run.Runner}
		attempt := RunAttempt{AttemptID: attemptID, ParentAttemptID: parentAttemptID, Runner: run.Runner, Lane: run.Lane}
		claimed, err := store.claimRunLeaseWithWorkSessionAttempt(run, "agent:codex", 1, defaultRunLeaseTTL, now,
			RuntimeLeaseClaimPrecondition{ExpectedLeaseState: LeaseStateUnclaimed, ExpectedWorkRevision: run.WorkRevision},
			RunAuthorization{Source: "codex", Actor: "agent:codex", Trigger: "work_start"}, attempt, identity)
		if err != nil || !claimed {
			t.Fatalf("claim %s: claimed=%v err=%v", attemptID, claimed, err)
		}
	}
	claim(run, "work-exec-parent", "")
	claim(child, "work-exec-child", "work-exec-parent")
	type row struct{ id, root, parent, kind, task, source string }
	load := func(attemptID string) row {
		t.Helper()
		var r row
		var generation int
		if err := store.queryRowScan(`SELECT execution_id, root_execution_id, parent_execution_id, node_kind, task_id, source, lease_generation FROM execution_records WHERE attempt_id = ?`,
			[]any{attemptID}, &r.id, &r.root, &r.parent, &r.kind, &r.task, &r.source, &generation); err != nil {
			t.Fatalf("work-session attempt %s has no execution record: %v", attemptID, err)
		}
		if generation != 0 {
			t.Fatalf("work-session execution must not carry a managed lease generation: %d", generation)
		}
		return r
	}
	parent, childRow := load("work-exec-parent"), load("work-exec-child")
	if parent.kind != string(ExecutionNodeRoot) || parent.root != parent.id || parent.task != run.ItemID || parent.source != "work_session" {
		t.Fatalf("parent execution = %#v", parent)
	}
	if childRow.kind != string(ExecutionNodeManagedAttempt) || childRow.parent != parent.id || childRow.root != parent.id || childRow.task != child.ItemID {
		t.Fatalf("child execution = %#v (parent %#v)", childRow, parent)
	}
}

func TestWorkSessionStartRefusalMatrix(t *testing.T) {
	slowTest(t)
	t.Run("dependency", func(t *testing.T) {
		vault, _ := workSessionFixture(t, 2)
		setAutomationV7TaskFields(t, vault, "APP-T-0002", map[string]any{"dependencies": []string{"APP-T-0001:hard"}})
		if err := startWorkSessionTest(t, vault, "APP-T-0002", "agent:b"); workSessionErrorCode(err) != "WORK_SESSION_DEPENDENCY_BLOCKED" {
			t.Fatalf("dependency refusal = %v", err)
		}
	})
	t.Run("human_gate", func(t *testing.T) {
		vault, _ := workSessionFixture(t, 1)
		if err := newV7Gate(Args{"vault": vault, "quiet": "true", "blocks": "APP-T-0001", "kind": "auth", "owner": "human:sarav", "action": "Complete account authorization.", "verification": "The account authorization is recorded.", "why-agent-cannot": "Only the account owner can authorize this integration."}); err != nil {
			t.Fatal(err)
		}
		if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); workSessionErrorCode(err) != "WORK_SESSION_HUMAN_GATE" {
			t.Fatalf("human refusal = %v", err)
		}
	})
	t.Run("terminal", func(t *testing.T) {
		vault, _ := workSessionFixture(t, 1)
		setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"status": "done", "readiness": "done"})
		if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); workSessionErrorCode(err) != "WORK_SESSION_TERMINAL" {
			t.Fatalf("terminal refusal = %v", err)
		}
	})
	t.Run("healthy_owner", func(t *testing.T) {
		vault, _ := workSessionFixture(t, 1)
		if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
			t.Fatal(err)
		}
		if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:b"); workSessionErrorCode(err) != "WORK_SESSION_HEALTHY_OWNER" {
			t.Fatalf("owner refusal = %v", err)
		}
	})
	t.Run("owned_path", func(t *testing.T) {
		vault, _ := workSessionFixture(t, 2)
		setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"owned_paths": []string{"cmd/tusker"}})
		setAutomationV7TaskFields(t, vault, "APP-T-0002", map[string]any{"owned_paths": []string{"cmd/tusker/work.go"}})
		if _, err := setProjectLocalConfigWithReadback(vault, "runtime.max_active_runs_per_project", 2); err != nil {
			t.Fatal(err)
		}
		if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
			t.Fatal(err)
		}
		if err := startWorkSessionTest(t, vault, "APP-T-0002", "agent:b"); workSessionErrorCode(err) != "OWNED_PATH_CONFLICT" {
			t.Fatalf("path refusal = %v", err)
		}
	})
	t.Run("unsafe_workspace", func(t *testing.T) {
		vault, _ := workSessionFixture(t, 1)
		wfFile, err := loadWorkflow(vault)
		if err != nil {
			t.Fatal(err)
		}
		wfFile.Data.Workspace.Strategy = string(WorkspaceStrategyShared)
		writeWorkflowForPreflightTest(t, vault, wfFile.Data, wfFile.Body)
		if _, err := setProjectLocalConfigWithReadback(vault, "workspace.strategy", "shared"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(vault), "tracked.txt"), []byte("dirty\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := gitFactOutput(filepath.Dir(vault), "add", "tracked.txt"); err != nil {
			t.Fatal(err)
		}
		if _, err := gitFactOutput(filepath.Dir(vault), "commit", "-m", "seed tracked file"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(vault), "tracked.txt"), []byte("changed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); workSessionErrorCode(err) != "WORK_SESSION_UNSAFE_WORKSPACE" {
			t.Fatalf("workspace refusal = %v", err)
		}
		store, err := OpenRuntimeStore(DefaultStateRoot())
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		if run, err := store.FindRun("APP-T-0001"); err != nil || run != nil {
			t.Fatalf("refused start created a run: run=%#v err=%v", run, err)
		}
	})
	t.Run("untracked_workspace", func(t *testing.T) {
		vault, _ := workSessionFixture(t, 1)
		if err := os.WriteFile(filepath.Join(filepath.Dir(vault), "untracked.txt"), []byte("new\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
			t.Fatalf("untracked file blocked start: %v", err)
		}
	})
}

func TestWorkSessionCurrentWorkspaceSnapshotsDirty(t *testing.T) {
	slowTest(t)
	vault, project := workSessionFixture(t, 1)
	repo := project.RepoRoot
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := gitFactOutput(repo, "add", "tracked.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := gitFactOutput(repo, "commit", "-m", "seed tracked file"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	t.Setenv("CODEX_THREAD_ID", "implementation-conversation")
	t.Setenv("TUSKER_ATTEMPT_ID", "")
	captureStdout(t, func() {
		if err := workSessionStartCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "agent:a", "source": "codex", "current-workspace": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	raw, err := os.ReadFile(filepath.Join(repo, ".tusker", "workspace.json"))
	if err != nil {
		t.Fatal(err)
	}
	var metadata WorkspaceMetadata
	if err := json.Unmarshal(raw, &metadata); err != nil {
		t.Fatal(err)
	}
	if !containsString(metadata.StartingDirtyPaths, "tracked.txt") {
		t.Fatalf("starting dirty paths = %v", metadata.StartingDirtyPaths)
	}
}

func TestWorkSessionDeadExpiredHolderReclaims(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:old"); err != nil {
		t.Fatal(err)
	}
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-4 * defaultRunLeaseTTL).Format(time.RFC3339)
	if _, err := store.db.Exec(`UPDATE runs SET lease_expires_at=?, process_pid=0, process_pgid=0 WHERE record_id=?`, old, "APP-T-0001"); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:new"); workSessionErrorCode(err) != "WORK_SESSION_HEALTHY_OWNER" {
		t.Fatalf("expired interactive holder must remain claimed: %v", err)
	} else if issue := errorToIssue(err); issue.Context == nil {
		t.Fatalf("holder refusal omitted blocker: %v", err)
	} else if context, ok := issue.Context.(map[string]any); !ok {
		t.Fatalf("holder refusal context = %#v", issue.Context)
	} else if blocker, ok := context["readiness_blocker"].(ReadinessBlocker); !ok || !strings.Contains(blocker.Remedy, "--break-glass") {
		t.Fatalf("holder refusal omitted break-glass remedy: %#v", context["readiness_blocker"])
	}
	store, _ = OpenRuntimeStore(DefaultStateRoot())
	defer store.Close()
	run, _ := store.FindRun("APP-T-0001")
	if run == nil || run.LeaseOwner != "agent:old" || run.LeaseGeneration != 1 {
		t.Fatalf("expired interactive holder was replaced: %#v", run)
	}
}

func TestWorkSessionLifecycleCASAndExactOnce(t *testing.T) {
	slowTest(t)
	for _, action := range []string{"fail", "release"} {
		t.Run(action, func(t *testing.T) {
			vault, _ := workSessionFixture(t, 1)
			if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
				t.Fatal(err)
			}
			if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:wrong", "reason": action}, action); err == nil {
				t.Fatal("wrong owner mutation succeeded")
			}
			if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:a", "revision": "999", "reason": action}, action); err == nil {
				t.Fatal("wrong revision mutation succeeded")
			}
			captureStdout(t, func() {
				if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:a", "reason": action}, action); err != nil {
					t.Fatal(err)
				}
			})
			if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:a", "reason": "again"}, action); err == nil {
				t.Fatal("second terminal mutation succeeded")
			}
			store, _ := OpenRuntimeStore(DefaultStateRoot())
			defer store.Close()
			run, _ := store.FindRun("APP-T-0001")
			attempts, _ := store.ListAttemptsForRun(run.ProjectID, run.RecordID)
			if run.LeaseState != string(LeaseStateReleased) || len(attempts) != 1 {
				t.Fatalf("terminal state run=%#v attempts=%#v", run, attempts)
			}
		})
	}
}

func TestRunsReleaseCannotBypassInteractiveWorkSession(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
		t.Fatal(err)
	}
	if err := runsReleaseCmd(Args{"id": "APP-T-0001", "reason": "bare"}); workSessionErrorCode(err) != errorMissingArg {
		t.Fatalf("bare legacy release = %v", err)
	}
	if err := runsReleaseCmd(Args{"id": "APP-T-0001", "by": "agent:other", "revision": "0", "reason": "foreign"}); err == nil {
		t.Fatal("foreign legacy release bypassed interactive owner")
	}
	if err := runsReleaseCmd(Args{"id": "APP-T-0001", "by": "agent:a", "reason": "missing revision"}); workSessionErrorCode(err) != errorMissingArg {
		t.Fatalf("legacy release without revision = %v", err)
	}
	captureStdout(t, func() {
		if err := runsReleaseCmd(Args{"id": "APP-T-0001", "by": "agent:a", "revision": "0", "reason": "done"}); err != nil {
			t.Fatal(err)
		}
	})
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.FindRun("APP-T-0001")
	if err != nil || run == nil || LeaseState(run.LeaseState) != LeaseStateReleased || run.LeaseOwner != "" {
		t.Fatalf("exact owner release did not retire session: run=%#v err=%v", run, err)
	}
}

func TestRunsReleaseBreakGlassPersistsActorAndFencesStaleSnapshot(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
		t.Fatal(err)
	}
	output := captureStdout(t, func() {
		if err := runsReleaseCmd(Args{"id": "APP-T-0001", "break-glass": "true", "by": "human:sarav", "reason": "incident recovery", "json": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	var response struct {
		Actor string `json:"actor"`
	}
	if err := json.Unmarshal([]byte(output), &response); err != nil || response.Actor != "human:sarav" {
		t.Fatalf("break-glass response attribution = %#v err=%v", response, err)
	}
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	run, err := store.FindRun("APP-T-0001")
	if err != nil || run == nil || !strings.Contains(run.LastError, "break_glass actor=human:sarav reason=incident recovery") {
		_ = store.Close()
		t.Fatalf("durable break-glass attribution = %#v err=%v", run, err)
	}
	_ = store.Close()

	store, stale := ownershipStoreFixture(t, "APP-T-BREAK-GLASS-CAS")
	stale.HandRun = true
	stale.LeaseState, stale.LeaseOwner, stale.LeaseGeneration = string(LeaseStateClaimed), "agent:old", 1
	stale.LeaseExpiresAt = time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	if err := store.UpsertRun(stale); err != nil {
		t.Fatal(err)
	}
	takeover := stale
	takeover.LeaseOwner, takeover.LeaseGeneration = "agent:new", 2
	if ok, err := store.UpdateRunIfLease(takeover, "agent:old", 1); err != nil || !ok {
		t.Fatalf("takeover: ok=%v err=%v", ok, err)
	}
	if err := finishRuntimeRunIfSnapshot(store, &stale, LeaseStateReleased, AttemptOutcomeAbandoned, 0, "break_glass actor=human:sarav reason=late", false); workSessionErrorCode(err) != "CAS_CONFLICT" {
		t.Fatalf("stale break-glass snapshot = %v", err)
	}
	live, err := store.FindRun(stale.RecordID)
	if err != nil || live == nil || live.LeaseOwner != "agent:new" || live.LeaseGeneration != 2 {
		t.Fatalf("stale break-glass overwrote takeover: %#v err=%v", live, err)
	}
}

func TestWorkSessionHeartbeatAndSubmitCAS(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
		t.Fatal(err)
	}
	if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:wrong"}, "heartbeat"); err == nil {
		t.Fatal("wrong owner heartbeat succeeded")
	}
	captureStdout(t, func() {
		if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:a"}, "heartbeat"); err != nil {
			t.Fatal(err)
		}
	})
	captureStdout(t, func() {
		if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:a", "deliverable": "done", "verification": "A1 pass", "gate-verdicts": "A1=pass"}, "submit"); err != nil {
			t.Fatal(err)
		}
	})
	if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:a", "deliverable": "again", "verification": "A1 pass", "gate-verdicts": "A1=pass"}, "submit"); err == nil {
		t.Fatal("second submit succeeded")
	}
	store, _ := OpenRuntimeStore(DefaultStateRoot())
	defer store.Close()
	run, _ := store.FindRun("APP-T-0001")
	attempts, _ := store.ListAttemptsForRun(run.ProjectID, run.RecordID)
	data, _, _ := parseFrontmatterMustRead(filepath.Join(vault, "work", "tasks", "APP-T-0001.md"))
	if run.LeaseState != string(LeaseStateReleased) || run.AttemptOutcome != string(AttemptOutcomeSucceeded) || len(attempts) != 1 || stringField(data, "status") != "review" {
		t.Fatalf("submit did not retire exactly once into review: run=%#v attempts=%#v status=%s", run, attempts, stringField(data, "status"))
	}
}

func TestWorkSessionCurrentWorkspaceSubmitBindsReviewCandidate(t *testing.T) {
	slowTest(t)
	vault, project := workSessionFixture(t, 1)
	configureWorkSessionMaterialScope(t, vault)
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"work_revision": 0})
	t.Chdir(project.RepoRoot)
	t.Setenv("CODEX_THREAD_ID", "implementation-conversation")
	t.Setenv("TUSKER_ATTEMPT_ID", "")
	path := filepath.Join(project.RepoRoot, "owned", "implementation.go")
	material := []byte("package owned\n// actual uncommitted implementation\n")
	if err := os.WriteFile(path, material, 0o644); err != nil {
		t.Fatal(err)
	}
	head, _ := gitRevParse(project.RepoRoot, "HEAD")
	index, err := gitFactOutput(project.RepoRoot, "diff", "--cached")
	if err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() {
		if err := workSessionStartCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "agent:implementer", "current-workspace": "true"}); err != nil {
			t.Fatal(err)
		}
		if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:implementer", "deliverable": "implementation", "verification": "A1 checked", "gate-verdicts": "A1=pass"}, "submit"); err != nil {
			t.Fatal(err)
		}
	})
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.FindRunScoped(project.ProjectID, "APP-T-0001")
	if err != nil || run == nil {
		t.Fatalf("submitted run: %#v %v", run, err)
	}
	task, err := resolveV7Note(vault, "APP-T-0001", "task")
	if err != nil {
		t.Fatal(err)
	}
	if run.WorkRevision != 1 || intField(task.Data, "work_revision") != 1 || stringField(task.Data, "source_sha") != head {
		t.Fatalf("submission lacks captured identity: run=%#v task=%#v", run, task.Data)
	}
	for _, row := range parseV7VerificationRows(task.Body) {
		if row.Result != "pending" {
			t.Fatalf("submission fabricated verification: %#v", row)
		}
	}
	t.Setenv("CODEX_THREAD_ID", "independent-review-conversation")
	captureStdout(t, func() {
		if err := workSessionReviewCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "reviewer:agent", "source": "codex"}); err != nil {
			t.Fatal(err)
		}
	})
	currentHead, _ := gitRevParse(project.RepoRoot, "HEAD")
	currentIndex, _ := gitFactOutput(project.RepoRoot, "diff", "--cached")
	currentMaterial, _ := os.ReadFile(path)
	if currentHead != head || currentIndex != index || string(currentMaterial) != string(material) {
		t.Fatal("submission or review changed checkout, index, or implementation")
	}
}

func TestWorkSessionInteractiveReviewRejectsMaterialDrift(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	configureWorkSessionMaterialScope(t, vault)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:implementer"); err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() {
		if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:implementer", "deliverable": "implementation", "verification": "A1 pass", "gate-verdicts": "A1=pass"}, "submit"); err != nil {
			t.Fatal(err)
		}
	})
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.FindRun("APP-T-0001")
	if err != nil || run == nil {
		t.Fatalf("completed implementation run: %#v err=%v", run, err)
	}
	attempts, err := store.ListAttemptsForRun(run.ProjectID, run.RecordID)
	if err != nil || len(attempts) != 1 || attempts[0].EndState.MaterialFingerprint == "" {
		t.Fatalf("completed material fingerprint: %#v err=%v", attempts, err)
	}
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"source_sha": attempts[0].EndState.HeadSHA})
	if err := os.WriteFile(filepath.Join(attempts[0].WorkspacePath, "owned", "review-material-drift.go"), []byte("untracked source changed after execute\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := workSessionReviewCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "reviewer:agent", "source": "codex"}); err == nil || !strings.Contains(err.Error(), "workspace material changed") {
		t.Fatalf("review accepted changed untracked implementation material: %v", err)
	}
}

func TestWorkSessionInteractiveReviewRejectsTrackedMaterialDrift(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	configureWorkSessionMaterialScope(t, vault)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:implementer"); err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() {
		if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:implementer", "deliverable": "implementation", "verification": "A1 pass", "gate-verdicts": "A1=pass"}, "submit"); err != nil {
			t.Fatal(err)
		}
	})
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.FindRun("APP-T-0001")
	if err != nil || run == nil {
		t.Fatalf("completed implementation run: %#v err=%v", run, err)
	}
	attempts, err := store.ListAttemptsForRun(run.ProjectID, run.RecordID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("completed implementation attempt: %#v err=%v", attempts, err)
	}
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"source_sha": attempts[0].EndState.HeadSHA})
	if err := os.WriteFile(filepath.Join(attempts[0].WorkspacePath, "owned", "implementation.go"), []byte("package owned\n// changed after execute\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := workSessionReviewCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "reviewer:agent", "source": "codex"}); err == nil || !strings.Contains(err.Error(), "workspace material changed") {
		t.Fatalf("review accepted changed tracked implementation material: %v", err)
	}
}

func TestWorkSessionInteractiveReviewRejectsMaterialScopeDrift(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	configureWorkSessionMaterialScope(t, vault)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:implementer"); err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() {
		if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:implementer", "deliverable": "implementation", "verification": "A1 pass", "gate-verdicts": "A1=pass"}, "submit"); err != nil {
			t.Fatal(err)
		}
	})
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.FindRun("APP-T-0001")
	if err != nil || run == nil {
		t.Fatalf("completed implementation run: %#v err=%v", run, err)
	}
	attempts, err := store.ListAttemptsForRun(run.ProjectID, run.RecordID)
	if err != nil || len(attempts) != 1 {
		t.Fatalf("completed implementation attempt: %#v err=%v", attempts, err)
	}
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"source_sha": attempts[0].EndState.HeadSHA, "owned_paths": []string{"narrowed"}})
	if err := workSessionReviewCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "reviewer:agent", "source": "codex"}); err == nil || !strings.Contains(err.Error(), "material scope changed") {
		t.Fatalf("review accepted narrowed material scope: %v", err)
	}
}

func TestWorkSessionInteractiveReviewMaterialScopeIgnoresUnrelatedAndControlWrites(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	configureWorkSessionMaterialScope(t, vault)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:implementer"); err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() {
		if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:implementer", "deliverable": "implementation", "verification": "A1 pass", "gate-verdicts": "A1=pass"}, "submit"); err != nil {
			t.Fatal(err)
		}
	})
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	run, err := store.FindRun("APP-T-0001")
	if err != nil || run == nil {
		t.Fatalf("completed implementation run: %#v err=%v", run, err)
	}
	attempts, err := store.ListAttemptsForRun(run.ProjectID, run.RecordID)
	if err != nil || len(attempts) != 1 || strings.Join(attempts[0].EndState.MaterialScope, ",") != ".tusker/specs/test-fixture.md,owned" {
		t.Fatalf("declared material scope not persisted: %#v err=%v", attempts, err)
	}
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"source_sha": attempts[0].EndState.HeadSHA})
	if err := os.WriteFile(filepath.Join(attempts[0].WorkspacePath, "other-task.go"), []byte("package other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(attempts[0].WorkspacePath, ".tusker", "evidence"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(attempts[0].WorkspacePath, ".tusker", "evidence", "review.md"), []byte("operational evidence\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := workSessionReviewCmd(Args{"vault": vault, "id": "APP-T-0001", "by": "reviewer:agent", "source": "codex"}); err != nil {
		t.Fatalf("unrelated or control-plane write invalidated review: %v", err)
	}
}

func TestWorkSessionTaskRevisionDriftRefusesMutation(t *testing.T) {
	slowTest(t)
	vault, _ := workSessionFixture(t, 1)
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
		t.Fatal(err)
	}
	setAutomationV7TaskFields(t, vault, "APP-T-0001", map[string]any{"work_revision": 2})
	if err := workSessionLifecycleCmd(Args{"id": "APP-T-0001", "by": "agent:a", "reason": "stale"}, "fail"); workSessionErrorCode(err) != "WORK_SESSION_STALE" {
		t.Fatalf("stale task revision mutation = %v", err)
	}
}

func TestDispatchedWorkerScopesProjectWithoutOpeningMachineStore(t *testing.T) {
	t.Setenv("TUSKER_ATTEMPT_ID", "attempt-1")
	t.Setenv("TUSKER_PROJECT_ID", "project-1")
	t.Setenv("TUSKER_STATE_ROOT", filepath.Join(t.TempDir(), "missing", "state"))
	args := Args{"project": "wrong-project"}
	if err := scopeWorkSessionProject(args); err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "project-1", args.String("project"), "worker project scope")
}

func TestWorkSessionNotificationIsExactRunHintAndDoesNotSpawn(t *testing.T) {
	slowTest(t)
	shortState, err := os.MkdirTemp(shortTempParent(), "tws-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortState) })
	t.Setenv("TUSKER_STATE_ROOT", shortState)
	vault := pickupV7TestVault(t)
	if err := writeDefaultWorkflow(vault); err != nil {
		t.Fatal(err)
	}
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Notify", "risk": "low", "priority": "p0", "owned-paths": "src", "v7": "true"}, newV7Task)
	makeV7TaskDispatchableForTest(t, vault, "APP-T-0001")
	initializeOrchestrationGitRepo(t, filepath.Dir(vault))
	registerAutomationTestProject(t, vault)
	requests := make(chan daemonControlRequest, 2)
	server, err := startDaemonControlServer(DefaultStateRoot(), func(_ context.Context, req daemonControlRequest) daemonControlResponse {
		requests <- req
		return daemonControlResponse{OK: true}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if err := startWorkSessionTest(t, vault, "APP-T-0001", "agent:a"); err != nil {
		t.Fatal(err)
	}
	select {
	case req := <-requests:
		if req.Command != "reconcile_project" || req.Cause != "work_session" || len(req.Changes) != 1 || req.Changes[0].ID != "APP-T-0001" || req.Changes[0].Kind != "run" || !strings.HasPrefix(req.Changes[0].Revision, "lease:") {
			t.Fatalf("notification = %#v", req)
		}
	case <-time.After(time.Second):
		t.Fatal("missing work-session notification")
	}
	store, _ := OpenRuntimeStore(DefaultStateRoot())
	defer store.Close()
	runs, _ := store.ListRuns()
	if len(runs) != 1 || runs[0].ProcessPID != 0 || runs[0].ProcessPGID != 0 {
		t.Fatalf("interactive start spawned work: %#v", runs)
	}
}
