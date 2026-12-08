package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestIntegrationBranchCut(t *testing.T) {
	slowTest(t)
	repo, vault := newLandTestRepo(t, 2, "true")

	mainRev := strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "main"))
	integrationRev := strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "integration/W-0001"))
	assertEqual(t, mainRev, integrationRev, "integration branch cut from main")

	waveData, _, err := parseFrontmatterMustRead(filepath.Join(vault, "work", "waves", "W-0001.md"))
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "integration/W-0001", stringField(waveData, "integration_branch"), "wave integration branch")
}

func TestWorktreeFromIntegration(t *testing.T) {
	slowTest(t)
	repo, vault := newLandTestRepo(t, 2, "test -f sibling.txt")
	commitLandBranch(t, repo, "task/APP-T-0001", "integration/W-0001", map[string]string{"sibling.txt": "landed sibling\n"})
	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "APP-T-0001"}); err != nil {
		t.Fatal(err)
	}

	manager := NewWorkspaceManager()
	workspace, err := manager.Prepare(WorkspacePrepareRequest{
		ProjectID: "app", ProjectKey: "app", RecordID: "APP-T-0002", ItemID: "APP-T-0002",
		BranchName: "task/APP-T-0002", BranchBase: "integration/W-0001",
		RepoRoot: repo, StateRoot: t.TempDir(), Strategy: WorkspaceStrategyWorktree,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Cleanup(workspace.Path) }()
	assertEqual(t, "landed sibling\n", mustReadIndexTest(t, filepath.Join(workspace.Path, "sibling.txt")), "worktree sees landed sibling content")
	assertEqual(t, "task/APP-T-0002", strings.TrimSpace(gitDirOutput(t, workspace.Path, "rev-parse", "--abbrev-ref", "HEAD")), "worktree task branch")
}

func TestReviewWorkspaceIsPinnedToImplementationSource(t *testing.T) {
	slowTest(t)
	repo, vault := newLandTestRepo(t, 1, "true")
	sourceSHA := commitLandBranch(t, repo, "task/APP-T-0001", "integration/W-0001", map[string]string{
		"artifacts/delivery/APP-T-0001.svg": "review this exact delivery\n",
	})
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	branchName, branchBase, err := v7WorkspaceBranchForLane(vault, idx.Tasks["APP-T-0001"], runLaneReview, WorkspaceStrategyWorktree)
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, sourceSHA, branchBase, "review workspace source commit")
	assertEqual(t, v7ReviewBranchName("APP-T-0001", sourceSHA), branchName, "review workspace branch")

	manager := NewWorkspaceManager()
	workspace, err := manager.Prepare(WorkspacePrepareRequest{
		ProjectID: "app", ProjectKey: "app", RecordID: "APP-T-0001", ItemID: "APP-T-0001",
		BranchName: branchName, BranchBase: branchBase,
		RepoRoot: repo, StateRoot: t.TempDir(), Strategy: WorkspaceStrategyWorktree,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Cleanup(workspace.Path) }()
	assertEqual(t, "review this exact delivery\n", mustReadIndexTest(t, filepath.Join(workspace.Path, "artifacts/delivery/APP-T-0001.svg")), "review workspace artifact")
	assertEqual(t, branchName, strings.TrimSpace(gitDirOutput(t, workspace.Path, "rev-parse", "--abbrev-ref", "HEAD")), "review workspace branch checkout")
}

func TestSharedReviewWorkspaceDoesNotRequireWorkerOwnedBranch(t *testing.T) {
	_, vault := newLandTestRepo(t, 1, "true")
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	branch, _, err := v7WorkspaceBranchForLane(vault, idx.Tasks["APP-T-0001"], runLaneReview, WorkspaceStrategyShared)
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "task/APP-T-0001", branch, "shared workspace retains task identity without requiring its ref")
}

func TestArmedWaveLanding(t *testing.T) {
	slowTest(t)
	repo, vault := newLandTestRepo(t, 2, "test -f a.txt && test -f b.txt")
	commitLandBranch(t, repo, "task/APP-T-0001", "integration/W-0001", map[string]string{"a.txt": "a\n"})
	commitLandBranch(t, repo, "task/APP-T-0002", "integration/W-0001", map[string]string{"b.txt": "b\n"})

	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "APP-T-0001", "_pos1": "APP-T-0002"}); err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "a\n", gitShowFile(t, repo, "integration/W-0001", "a.txt"), "integration branch has first batch file")
	assertEqual(t, "b\n", gitShowFile(t, repo, "integration/W-0001", "b.txt"), "integration branch has second batch file")
	if gitShowFileOK(repo, "main", "a.txt") {
		t.Fatal("green task batch should land to integration, not main")
	}

	waveData, _, err := parseFrontmatterMustRead(filepath.Join(vault, "work", "waves", "W-0001.md"))
	if err != nil {
		t.Fatal(err)
	}
	landings := normalizeLandingAudit(waveData["landings"])
	if len(landings) != 2 {
		t.Fatalf("expected two landing audit rows, got %#v", landings)
	}
	for _, row := range landings {
		assertEqual(t, "pass", stringField(row, "gate_result"), "green batch audit result")
		if stringField(row, "branch") == "" || stringField(row, "timestamp") == "" {
			t.Fatalf("landing audit missing branch/timestamp: %#v", row)
		}
	}
}

func TestLandTerminalStateMonotonic(t *testing.T) {
	slowTest(t)
	repo, vault := newLandTestRepo(t, 1, "true")
	taskRel := ".tusker/work/tasks/APP-T-0001.md"
	reviewContent, err := readText(filepath.Join(repo, taskRel))
	if err != nil {
		t.Fatal(err)
	}
	setWaveTaskState(t, vault, "APP-T-0001", "done", "done", "2026-07-08T02:30:00Z")
	runGitDir(t, repo, "add", taskRel)
	runGitDir(t, repo, "commit", "-m", "close task")
	runGitDir(t, repo, "branch", "-f", "integration/W-0001", "main")
	commitLandBranch(t, repo, "task/APP-T-0001", "integration/W-0001", map[string]string{
		taskRel:     reviewContent,
		"stale.txt": "stale branch content\n",
	})

	err = landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "APP-T-0001"})
	if err == nil {
		t.Fatal("expected terminal task rewind to fail landing")
	}
	if !strings.Contains(err.Error(), "terminal task state rewind refused") {
		t.Fatalf("expected terminal rewind conflict, got %v", err)
	}
	integrationData, _, err := parseFrontmatter(gitShowFile(t, repo, "integration/W-0001", taskRel))
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "done", stringField(integrationData, "status"), "integration task status")
	canonicalData, _, err := parseFrontmatterMustRead(filepath.Join(vault, "work", "tasks", "APP-T-0001.md"))
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "done", stringField(canonicalData, "status"), "canonical task status")
	assertEqual(t, "2026-07-08T02:30:00Z", stringField(canonicalData, "closed_at"), "canonical closed_at")
}

func TestArmedWaveBisect(t *testing.T) {
	slowTest(t)
	repo, vault := newLandTestRepo(t, 2, "if [ -f good.txt ] && [ -f bad.txt ]; then echo semantic conflict; exit 1; fi")
	commitLandBranch(t, repo, "task/APP-T-0001", "integration/W-0001", map[string]string{"good.txt": "good\n"})
	commitLandBranch(t, repo, "task/APP-T-0002", "integration/W-0001", map[string]string{"bad.txt": "bad\n"})

	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "APP-T-0001", "_pos1": "APP-T-0002"}); err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "good\n", gitShowFile(t, repo, "integration/W-0001", "good.txt"), "good branch landed")
	if gitShowFileOK(repo, "integration/W-0001", "bad.txt") {
		t.Fatal("bad branch should not land into integration")
	}

	taskData, _, err := parseFrontmatterMustRead(filepath.Join(vault, "work", "tasks", "APP-T-0002.md"))
	if err != nil {
		t.Fatal(err)
	}
	assertEqual(t, "rework", stringField(taskData, "status"), "bad task status")
	if !strings.Contains(stringField(taskData, "next_action"), "semantic conflict") {
		t.Fatalf("expected failing gate output attached to next_action, got %q", stringField(taskData, "next_action"))
	}
	waveData, _, err := parseFrontmatterMustRead(filepath.Join(vault, "work", "waves", "W-0001.md"))
	if err != nil {
		t.Fatal(err)
	}
	landings := normalizeLandingAudit(waveData["landings"])
	if len(landings) != 2 || stringField(landings[1], "gate_result") != "fail" {
		t.Fatalf("expected pass+fail audit rows, got %#v", landings)
	}
}

func TestWaveLandToMain(t *testing.T) {
	slowTest(t)
	repo, vault := newLandTestRepo(t, 1, "test -f shipped.txt")
	commitLandBranch(t, repo, "task/APP-T-0001", "integration/W-0001", map[string]string{"shipped.txt": "shipped\n"})
	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "APP-T-0001"}); err != nil {
		t.Fatal(err)
	}
	setWaveTaskState(t, vault, "APP-T-0001", "done", "done", "2026-07-07T02:00:00Z")
	commitCanonicalTaskStateToIntegration(t, repo, vault, "APP-T-0001")
	perTaskLandingForTest(t, vault)

	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "W-0001"}); err != nil {
		t.Fatal(err)
	}
	parents := strings.Fields(gitDirOutput(t, repo, "rev-list", "--parents", "-n", "1", "main"))
	if len(parents) != 3 {
		t.Fatalf("expected one two-parent wave merge commit on main, got %v", parents)
	}
	assertEqual(t, "Wave W-0001: Landing batch", strings.TrimSpace(gitDirOutput(t, repo, "log", "-1", "--format=%s", "main")), "wave merge title")
	if gitBranchExists(repo, "integration/W-0001") {
		t.Fatal("integration branch should be deleted after wave landing")
	}
	assertEqual(t, "shipped\n", gitShowFile(t, repo, "main", "shipped.txt"), "main has wave content")
}

func TestWaveLandCheckedOutCleanMainSyncsWorktree(t *testing.T) {
	slowTest(t)
	repo, vault := newLandReadyForMainAdvanceTest(t, "checked-out.txt", "checked out\n")

	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "W-0001"}); err != nil {
		t.Fatalf("wave land with checked-out clean main failed: %v", err)
	}
	mainRev := strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "main"))
	headRev := strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "HEAD"))
	assertEqual(t, mainRev, headRev, "checked-out main HEAD must advance with branch ref")
	assertEqual(t, "checked out\n", mustReadIndexTest(t, filepath.Join(repo, "checked-out.txt")), "checked-out main worktree has landed file")
	dirty, err := inPlaceDirtyPaths(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirty) > 0 {
		t.Fatalf("checked-out main should not be stale or dirty outside .tusker after land: %v", dirty)
	}
	if gitBranchExists(repo, "integration/W-0001") {
		t.Fatal("integration branch should be deleted after checked-out main land")
	}
}

func TestWaveLandCheckedOutDirtyMainRefusesBeforeMove(t *testing.T) {
	slowTest(t)
	repo, vault := newLandReadyForMainAdvanceTest(t, "dirty-main.txt", "dirty main land\n")
	mainBefore := strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "main"))
	if err := writeText(filepath.Join(repo, "operator.txt"), "operator local change\n"); err != nil {
		t.Fatal(err)
	}

	err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "W-0001"})
	if err == nil {
		t.Fatal("expected dirty checked-out main to refuse wave land")
	}
	msg := err.Error()
	for _, want := range []string{"main is checked out", "dirty paths", "operator.txt"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("dirty main refusal missing %q in %v", want, err)
		}
	}
	assertEqual(t, mainBefore, strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "main")), "dirty refusal must not move main ref")
	if !gitBranchExists(repo, "integration/W-0001") {
		t.Fatal("dirty refusal must leave integration branch intact")
	}
}

func TestWaveLandDefaultBranchNotCheckedOutUsesUpdateRefFastPath(t *testing.T) {
	slowTest(t)
	repo, vault := newLandReadyForMainAdvanceTest(t, "fast-path.txt", "fast path\n")
	runGitDir(t, repo, "checkout", "-b", "operator-work", "main")
	operatorHead := strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "HEAD"))

	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "W-0001"}); err != nil {
		t.Fatalf("wave land with main not checked out failed: %v", err)
	}
	assertEqual(t, operatorHead, strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "HEAD")), "non-main checkout must not be reset by fast path")
	assertEqual(t, "operator-work", strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "--abbrev-ref", "HEAD")), "operator branch remains checked out")
	assertEqual(t, "fast path\n", gitShowFile(t, repo, "main", "fast-path.txt"), "main advanced through update-ref fast path")
	if gitBranchExists(repo, "integration/W-0001") {
		t.Fatal("integration branch should be deleted after fast-path land")
	}
}

func TestWaveLandSummaryStillReportsMainMove(t *testing.T) {
	slowTest(t)
	repo, vault := newLandReadyForMainAdvanceTest(t, "summary-main.txt", "summary\n")

	var landErr error
	output := captureStdout(t, func() {
		landErr = landV7Cmd(Args{"vault": vault, "_pos0": "W-0001"})
	})
	if landErr != nil {
		t.Fatal(landErr)
	}
	for _, want := range []string{"main: moved to", "Wave W-0001: Landing batch"} {
		if !strings.Contains(output, want) {
			t.Fatalf("wave landing summary missing %q in:\n%s", want, output)
		}
	}
	assertEqual(t, "summary\n", gitShowFile(t, repo, "main", "summary-main.txt"), "summary path still lands content")
}

func newLandReadyForMainAdvanceTest(t *testing.T, fileName, content string) (string, string) {
	return newLandReadyForMainAdvanceTestInStateRoot(t, fileName, content, DefaultStateRoot())
}

// skipWithoutIsolatedLandingGate skips tests that land through the full gate,
// which only runs in macOS sandbox-exec.
func skipWithoutIsolatedLandingGate(t *testing.T) {
	t.Helper()
	if _, err := landingGateSandboxPath(); err != nil {
		t.Skip("isolated full gate unavailable: " + err.Error())
	}
}

func newLandReadyForMainAdvanceTestInStateRoot(t *testing.T, fileName, content, stateRoot string) (string, string) {
	t.Helper()
	skipWithoutIsolatedLandingGate(t)
	repo, vault := newLandTestRepo(t, 1, "test -f "+yamlQuoteForShellTest(fileName))
	sourceSHA := commitLandBranch(t, repo, "task/APP-T-0001", "integration/W-0001", map[string]string{fileName: content})
	setDepartureTaskSourceForTest(t, vault, "APP-T-0001", sourceSHA)
	if err := landFrozenSourcesAsIssuedDepartureInStateRoot(t, repo, vault,
		Args{"vault": vault, "quiet": "true", "actor": "daemon:departure:land-ready-fixture", "_pos0": "APP-T-0001"},
		map[string]string{"APP-T-0001": sourceSHA},
		stateRoot,
	); err != nil {
		t.Fatalf("task land setup failed: %v", err)
	}
	setWaveTaskState(t, vault, "APP-T-0001", "done", "done", "2026-07-07T02:00:00Z")
	commitCanonicalTaskStateToIntegration(t, repo, vault, "APP-T-0001")
	perTaskLandingForTest(t, vault)
	return repo, vault
}

// perTaskLandingForTest turns off scheduled promotion, the default: tasks
// land on main and `tusker land <W>` merges a wave left staged on its
// integration branch, as after upgrading a project with a wave in flight.
func perTaskLandingForTest(t *testing.T, vault string) {
	t.Helper()
	setScheduledPromotionPolicyForTest(t, vault, scheduledPromotionDisabled)
}

func yamlQuoteForShellTest(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func TestLandIdempotent(t *testing.T) {
	slowTest(t)
	repo, vault := newLandTestRepo(t, 1, "test -f shipped.txt")
	commitLandBranch(t, repo, "task/APP-T-0001", "integration/W-0001", map[string]string{"shipped.txt": "shipped\n"})
	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "APP-T-0001"}); err != nil {
		t.Fatal(err)
	}
	setWaveTaskState(t, vault, "APP-T-0001", "done", "done", "2026-07-07T02:00:00Z")
	commitCanonicalTaskStateToIntegration(t, repo, vault, "APP-T-0001")

	mainRev := strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "main"))
	integrationRev := strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "integration/W-0001"))
	mergeCommit := strings.TrimSpace(gitDirOutput(t, repo, "commit-tree", "integration/W-0001^{tree}", "-p", mainRev, "-p", integrationRev, "-m", "Wave W-0001: Landing batch"))
	runGitDir(t, repo, "update-ref", "refs/heads/main", mergeCommit, mainRev)
	perTaskLandingForTest(t, vault)

	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "W-0001"}); err != nil {
		t.Fatal(err)
	}
	assertEqual(t, mergeCommit, strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "main")), "idempotent rerun keeps existing merge commit")
	if gitBranchExists(repo, "integration/W-0001") {
		t.Fatal("idempotent rerun should clean up integration branch")
	}
}

func newLandTestRepo(t *testing.T, tasks int, gate string) (string, string) {
	t.Helper()
	repo := t.TempDir()
	runGitDir(t, repo, "init", "-b", "main")
	runGitDir(t, repo, "config", "user.email", "test@example.com")
	runGitDir(t, repo, "config", "user.name", "Test User")
	if err := writeText(managedTuskerConfigPath(filepath.Join(repo, defaultRepoVaultDir)), "schema: tusker.config/v1\nproject_id: app\nbranches:\n  default_branch: main\n  control:\n    - main\nruntime:\n  mutation_mode: single_user_local\nautomation:\n  validation:\n    commands:\n      - "+yamlQuoteForTest(gate)+"\n"); err != nil {
		t.Fatal(err)
	}
	vault := filepath.Join(repo, ".tusker")
	mustWave(t, Args{"vault": vault, "quiet": "true"}, bootstrap)
	mustWave(t, Args{"vault": vault, "quiet": "true", "acronym": "APP", "title": "App", "summary": "Landing tests.", "v7": "true"}, newV7Epic)
	for i := 1; i <= tasks; i++ {
		mustWave(t, Args{
			"vault": vault, "quiet": "true", "epic": "APP",
			"title": "Task " + padNumber(i), "risk": "low", "priority": "p2", "owned-paths": "src", "v7": "true",
		}, newV7Task)
	}
	if err := writeText(filepath.Join(repo, "README.md"), "seed\n"); err != nil {
		t.Fatal(err)
	}
	// These fixtures exercise wave staging on integration/W-0001, which only
	// scheduled promotion keeps; the default lands each task on main.
	setScheduledPromotionPolicyForTest(t, vault, scheduledPromotionStage)
	runGitDir(t, repo, "add", ".")
	runGitDir(t, repo, "commit", "-m", "seed")
	waveArgs := Args{"vault": vault, "quiet": "true", "_pos0": "Landing batch"}
	for i := 1; i <= tasks; i++ {
		waveArgs[fmt.Sprintf("_pos%d", i)] = "APP-T-" + padNumber(i)
	}
	mustWave(t, waveArgs, waveV7CreateCmd)
	runGitDir(t, repo, "add", "-A")
	runGitDir(t, repo, "commit", "-m", "record landing wave")
	runGitDir(t, repo, "branch", "-f", "integration/W-0001", "main")
	return repo, vault
}

func yamlQuoteForTest(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `\"`) + `"`
}

func commitLandBranch(t *testing.T, repo, branch, base string, files map[string]string) string {
	t.Helper()
	worktree := filepath.Join(t.TempDir(), sanitizeWorkspaceKey(branch))
	runGitDir(t, repo, "worktree", "add", "-b", branch, worktree, base)
	for path, content := range files {
		full := filepath.Join(worktree, path)
		if err := ensureDir(filepath.Dir(full)); err != nil {
			t.Fatal(err)
		}
		if err := writeText(full, content); err != nil {
			t.Fatal(err)
		}
	}
	runGitDir(t, worktree, "add", ".")
	runGitDir(t, worktree, "commit", "-m", branch)
	rev := strings.TrimSpace(gitDirOutput(t, worktree, "rev-parse", "HEAD"))
	runGitDir(t, repo, "worktree", "remove", "--force", worktree)
	return rev
}

func commitCanonicalTaskStateToIntegration(t *testing.T, repo, vault, taskID string) {
	t.Helper()
	branch := "integration/W-0001"
	old := strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", branch))
	worktree := filepath.Join(t.TempDir(), "integration-state")
	runGitDir(t, repo, "worktree", "add", "--detach", worktree, branch)
	rel := filepath.ToSlash(filepath.Join(".tusker", "work", "tasks", taskID+".md"))
	content := mustReadIndexTest(t, filepath.Join(vault, "work", "tasks", taskID+".md"))
	if err := writeText(filepath.Join(worktree, rel), content); err != nil {
		t.Fatal(err)
	}
	runGitDir(t, worktree, "add", "--", rel)
	runGitDir(t, worktree, "commit", "-m", "integrate task state "+taskID)
	next := strings.TrimSpace(gitDirOutput(t, worktree, "rev-parse", "HEAD"))
	runGitDir(t, repo, "worktree", "remove", "--force", worktree)
	runGitDir(t, repo, "update-ref", "refs/heads/"+branch, next, old)
}

func gitShowFile(t *testing.T, repo, ref, path string) string {
	t.Helper()
	return gitDirOutput(t, repo, "show", ref+":"+path)
}

func gitShowFileOK(repo, ref, path string) bool {
	return exec.Command("git", "-C", repo, "show", ref+":"+path).Run() == nil
}

// sharedWaveLandTest readies a wave in a shared-checkout project. An empty
// workspace.strategy means shared; no scheduled_promotion stanza keeps manual
// wave landing allowed.
func sharedWaveLandTest(t *testing.T) (string, string) {
	t.Helper()
	repo, vault := newLandReadyForMainAdvanceTest(t, "shared-land.txt", "shared land\n")
	wf := defaultWorkflow()
	wf.ScheduledPromotion = ScheduledPromotionPolicy{}
	_, body, _ := strings.Cut(strings.TrimPrefix(defaultWorkflowMarkdown(), "---\n"), "\n---\n")
	writeWorkflowForPreflightTest(t, vault, wf, body)
	return repo, vault
}

func TestWaveLandSharedCheckoutRetryRepairsIndexAfterFailedInstall(t *testing.T) {
	slowTest(t)
	for _, revert := range []bool{false, true} {
		t.Run(fmt.Sprintf("later landing reverts the file=%v", revert), func(t *testing.T) {
			repo, vault := sharedWaveLandTest(t)
			sharedCheckoutRename = func(string, string) error { return os.ErrPermission }
			err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "W-0001"})
			sharedCheckoutRename = os.Rename
			if err == nil {
				t.Fatal("a failed index install must fail the land")
			}
			lock := filepath.Join(repo, ".git", "index.lock")
			// With the prepared index still in the lock, the retry refuses and keeps the wave.
			if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "W-0001"}); err == nil || !strings.Contains(err.Error(), lock) {
				t.Fatalf("retry must report the stale lock, got %v", err)
			}
			if !gitBranchExists(repo, "integration/W-0001") {
				t.Fatal("a refused retry must keep the integration branch")
			}
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			// A later landing moves main past the wave merge before the retry.
			// Like Tusker's own landings, it builds its commit without the index.
			// When revert is set, it removes the wave's file again, which is the
			// pre-wave state the stale index still holds.
			tree := gitDirOutput(t, repo, "rev-parse", "main^{tree}")
			if revert {
				cmd := exec.Command("git", "-C", repo, "rm", "-q", "--cached", "shared-land.txt")
				scratch := filepath.Join(t.TempDir(), "index")
				cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+scratch)
				read := exec.Command("git", "-C", repo, "read-tree", "main")
				read.Env = cmd.Env
				write := exec.Command("git", "-C", repo, "write-tree")
				write.Env = cmd.Env
				if out, err := read.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				out, err := write.Output()
				if err != nil {
					t.Fatal(err)
				}
				tree = string(out)
			}
			later := strings.TrimSpace(gitDirOutput(t, repo, "commit-tree", strings.TrimSpace(tree), "-p", "main", "-m", "later landing"))
			runGitDir(t, repo, "update-ref", "refs/heads/main", later)
			if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "W-0001"}); err != nil {
				t.Fatalf("retry after clearing the lock: %v", err)
			}
			if staged := gitDirOutput(t, repo, "diff", "--cached", "--name-only"); strings.TrimSpace(staged) != "" {
				t.Fatalf("after the retry the index must match main, got staged %q", staged)
			}
			if gitBranchExists(repo, "integration/W-0001") {
				t.Fatal("a completed retry cleans up the integration branch")
			}
		})
	}
}

func TestWaveLandSharedCheckoutAdvancesInPlaceAroundOperatorWork(t *testing.T) {
	slowTest(t)
	repo, vault := sharedWaveLandTest(t)
	if shared, err := sharedCheckoutStrategy(vault); err != nil || !shared {
		t.Fatalf("fixture must use the shared strategy: shared=%v err=%v", shared, err)
	}
	if err := writeText(filepath.Join(repo, "operator.txt"), "operator local change\n"); err != nil {
		t.Fatal(err)
	}

	if err := landV7Cmd(Args{"vault": vault, "quiet": "true", "_pos0": "W-0001"}); err != nil {
		t.Fatalf("shared-checkout wave land must advance around unrelated operator work: %v", err)
	}
	assertEqual(t, strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "main")), strings.TrimSpace(gitDirOutput(t, repo, "rev-parse", "HEAD")), "checked-out main HEAD advances")
	assertEqual(t, "shared land\n", mustReadIndexTest(t, filepath.Join(repo, "shared-land.txt")), "landed file is on disk")
	assertEqual(t, "operator local change\n", mustReadIndexTest(t, filepath.Join(repo, "operator.txt")), "operator work is untouched")
	if status := gitDirOutput(t, repo, "status", "--porcelain", "--", "shared-land.txt"); strings.TrimSpace(status) != "" {
		t.Fatalf("landed file must be clean in the index, got %q", status)
	}
}
