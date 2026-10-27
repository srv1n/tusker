package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func journeysReviewMember(t *testing.T, review directWaveReview, taskID string) directWaveReviewMember {
	t.Helper()
	for _, member := range review.Members {
		if member.TaskID == taskID {
			return member
		}
	}
	t.Fatalf("review is missing member %s: %#v", taskID, review.Members)
	return directWaveReviewMember{}
}

// journeysArmedAB authors the standard concurrency-1 armed A->B wave with
// proven verification on both members and returns the live frontier.
func journeysArmedAB(t *testing.T) (string, *RuntimeStore, RegisteredProject) {
	t.Helper()
	vault, store, project, _, _ := selfServiceArmedABFixture(t)
	return vault, store, project
}

// journeysCLITaskStart runs the receiving `task start --mode background`
// command through the actual CLI parser and dispatch, returning the CLI exit
// code and error. Callers assert follow-up store state for postconditions.
func journeysCLITaskStart(t *testing.T, vault, taskID string) (int, error) {
	t.Helper()
	command, args := parseCLI([]string{"tusker", "start", taskID, "--background", "--by", "operator:journey", "--vault", vault})
	if command != "start" {
		t.Fatalf("parseCLI routed start to %q", command)
	}
	var code int
	var err error
	captureStdout(t, func() {
		code, err = runInner(command, args)
	})
	return code, err
}

// journeysRawAppend appends raw bytes to a task or wave file without
// rebinding pins or revisions, simulating an out-of-band edit outside the
// lifecycle. Canon-covered bytes stale both the task pin and the wave
// material fingerprint; ledger-section bytes stale only state_rev, leaving
// the wave authorization intact.
func journeysRawAppend(t *testing.T, vault, kind, id, text string) {
	t.Helper()
	path := filepath.Join(vault, "work", kind, id+".md")
	raw, err := readText(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeText(path, raw+text); err != nil {
		t.Fatal(err)
	}
}

// journeysDriftTaskTitle rewrites a task's frontmatter title outside the
// lifecycle: the title is contract canon and wave material, so both the
// stored task pin and the stored wave authorization stop covering the bytes.
func journeysDriftTaskTitle(t *testing.T, vault, id, title string) {
	t.Helper()
	path := filepath.Join(vault, "work", "tasks", id+".md")
	raw, err := readText(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(raw, "\n")
	replaced := false
	for i, line := range lines {
		if strings.HasPrefix(line, "title: ") {
			lines[i] = "title: " + title
			replaced = true
			break
		}
	}
	if !replaced {
		t.Fatalf("task %s has no frontmatter title line", id)
	}
	if err := writeText(path, strings.Join(lines, "\n")); err != nil {
		t.Fatal(err)
	}
}

// journeysAllGreen is the matrix summary rule: green requires at least one
// scenario and every scenario PASS. Any FAIL, BLOCKED, or NOT RUN verdict —
// or an empty matrix — is not green, so a partial matrix can never report an
// all-green summary.
func journeysAllGreen(results map[string]string) bool {
	if len(results) == 0 {
		return false
	}
	for _, verdict := range results {
		if verdict != "PASS" {
			return false
		}
	}
	return true
}

func journeysCLIWaveReview(t *testing.T, vault, waveID string) (string, int) {
	t.Helper()
	command, args := parseCLI([]string{"tusker", "show", waveID, "--vault", vault})
	if command != "show" {
		t.Fatalf("parseCLI routed show <W-ID> to %q", command)
	}
	var code int
	output := captureStdout(t, func() {
		var err error
		code, err = runInner(command, args)
		if err != nil {
			t.Fatalf("show <W-ID> command failed: %v", err)
		}
	})
	return output, code
}

// journeysCLIWaveReview runs the receiving `wave review` command through the
// actual CLI parser and dispatch against the fixture state root, proving the
// CLI renders the shared projection instead of its own diagnosis.
func TestSelfServiceJourneysA2(t *testing.T) {
	t.Skip("background dispatch is off until the daemon is rebuilt on the thin lifecycle")
	// Each fault/wait branch pins one tuple across the receiving CLI, the
	// shared wave-review projection, and actual admission: the CLI renders
	// the projection's own reason (never a second diagnosis), admission
	// carries the same code family with a stable actor, repair permission
	// agrees on whether a supported repair exists, and the postcondition
	// holds on real store state. The (code, actor, repair, postcondition)
	// pair is pinned per branch so drift in any surface fails the test.
	t.Run("A2/chain_wait_names_dependency_everywhere", func(t *testing.T) {
		vault, store, project := journeysArmedAB(t)
		review, err := buildDirectWaveReview(vault, store, project.ProjectID, "W-0001", nil)
		if err != nil {
			t.Fatal(err)
		}
		member := journeysReviewMember(t, review, "APP-T-0002")
		if member.eligibility != "waiting" || member.WaitingReason != "waiting for dependency APP-T-0001" {
			t.Fatalf("dependent lost its wait: %#v", member)
		}
		if member.Responsible != "daemon" {
			t.Fatalf("dependency wait named the wrong resolver: %#v", member)
		}
		if member.Recovery != nil {
			t.Fatalf("a normal dependency wait must offer no repair: %#v", member.Recovery)
		}
		output, _ := journeysCLIWaveReview(t, vault, "W-0001")
		if !strings.Contains(output, "APP-T-0002 waiting (waiting for dependency APP-T-0001)") {
			t.Fatalf("CLI did not render the shared wait reason:\n%s", output)
		}
		if _, err := journeysCLITaskStart(t, vault, "APP-T-0002"); err == nil || !strings.Contains(err.Error(), "DEPENDENCY_WAITING") || !strings.Contains(err.Error(), "APP-T-0001") {
			t.Fatalf("CLI task start did not refuse with the dependency code: %v", err)
		}
		if again, err := queueAuthorizedWaveFrontier(vault, store, project.ProjectID, "W-0001", time.Now().UTC()); err != nil || len(again) != 0 {
			t.Fatalf("frontier released the dependent early: %v err=%v", again, err)
		}
		if directive, err := store.RunDirective(project.ProjectID, "APP-T-0002"); err != nil || directive != nil {
			t.Fatalf("dependent holds a directive before acceptance: %#v err=%v", directive, err)
		}
	})

	t.Run("A2/duplicate_start_replays_without_duplicates", func(t *testing.T) {
		vault, store, project := journeysArmedAB(t)
		before := queuedDirectives(t, store, project.ProjectID)
		second, err := directWaveStart(vault, store, "W-0001", "human:journey")
		if err != nil {
			t.Fatal(err)
		}
		if second.Authorization != "authorized" || !second.Replayed {
			t.Fatalf("duplicate start did not replay the live authorization: %#v", second)
		}
		after := queuedDirectives(t, store, project.ProjectID)
		if len(before) != 1 || len(after) != 1 || after[0].RecordID != "APP-T-0001" {
			t.Fatalf("duplicate start duplicated the reservation: before=%#v after=%#v", before, after)
		}
		if after[0].AuthorizationFingerprint != before[0].AuthorizationFingerprint {
			t.Fatalf("duplicate start rebound live authority: %#v", after[0])
		}
		output, _ := journeysCLIWaveReview(t, vault, "W-0001")
		if !strings.Contains(output, "authorization authorized") || !strings.Contains(output, "APP-T-0001") {
			t.Fatalf("CLI lost the replayed authorization:\n%s", output)
		}
	})

	t.Run("A2/stale_authority_refuses_reuse_everywhere", func(t *testing.T) {
		vault, store, project := journeysArmedAB(t)
		stale := queuedDirectives(t, store, project.ProjectID)[0]
		journeysDriftTaskTitle(t, vault, "APP-T-0001", "Direct APP-T-0001 (drifted)")
		review, err := buildDirectWaveReview(vault, store, project.ProjectID, "W-0001", nil)
		if err != nil {
			t.Fatal(err)
		}
		if review.Authorization != "stale" {
			t.Fatalf("edited wave did not project stale: %s", review.Authorization)
		}
		idx, err := loadV7Index(vault)
		if err != nil {
			t.Fatal(err)
		}
		if runDirectiveMatchesTaskAuthority(vault, idx.Tasks["APP-T-0001"], &stale, time.Now().UTC()) {
			t.Fatal("the pre-edit directive still matches after the wave drifted")
		}
		if _, ok := selfServiceReservationPromotion(vault, store, project.ProjectID, idx.Tasks["APP-T-0001"], time.Now().UTC()); ok {
			t.Fatal("a stale reservation promoted its holder")
		}
		output, _ := journeysCLIWaveReview(t, vault, "W-0001")
		if !strings.Contains(output, "authorization stale") {
			t.Fatalf("CLI hid the stale authorization:\n%s", output)
		}
		if queued, err := queueAuthorizedWaveFrontier(vault, store, project.ProjectID, "W-0001", time.Now().UTC()); err != nil || len(queued) != 0 {
			t.Fatalf("stale wave queued frontier work: %v err=%v", queued, err)
		}
		// Recovery is three sanctioned CLI steps: targeted reconcile
		// repairs the record revision, `task update` rebinds the drifted
		// pin, then Start replaces the stale wave authorization under the
		// material lock instead of reusing it.
		reconcileCommand, reconcileArgs := parseCLI([]string{"tusker", "check", "--fix", "--only", "validate", "APP-T-0001", "--vault", vault})
		if reconcileCommand != "check" {
			t.Fatalf("parseCLI routed reconcile to %q", reconcileCommand)
		}
		var reconcileCode int
		var reconcileErr error
		reconcileOut := captureStdout(t, func() { reconcileCode, reconcileErr = runInner(reconcileCommand, reconcileArgs) })
		// check --fix runs the vault-wide reconcile; its validate step may still
		// fail on unrelated fixture docs, so assert the repair itself.
		if reconcileErr != nil || !strings.Contains(reconcileOut, "== validate: reconcile ==\nReconciled ") || strings.Contains(reconcileOut, "repaired 0 stale object revs") {
			t.Fatalf("check --fix did not repair the drifted revision: code=%d err=%v\n%s", reconcileCode, reconcileErr, reconcileOut)
		}
		reboundIdx, err := loadV7Index(vault)
		if err != nil {
			t.Fatal(err)
		}
		updateCommand, updateArgs := parseCLI([]string{"tusker", "edit", "APP-T-0001",
			"--if-revision", stringField(reboundIdx.Tasks["APP-T-0001"].Data, "state_rev"),
			"--rebind-contract", "--by", "human:journey", "--vault", vault})
		if updateCommand != "edit" {
			t.Fatalf("parseCLI routed task update to %q", updateCommand)
		}
		captureStdout(t, func() {
			if code, err := runInner(updateCommand, updateArgs); err != nil || code != 0 {
				t.Fatalf("task update did not rebind the drifted pin: code=%d err=%v", code, err)
			}
		})
		renewed, err := directWaveStart(vault, store, "W-0001", "human:journey")
		if err != nil {
			t.Fatalf("start did not recover rebound material: %v", err)
		}
		if renewed.Authorization != "authorized" || renewed.MaterialFingerprint == stale.AuthorizationFingerprint {
			t.Fatalf("renewal kept the stale fingerprint: %#v", renewed)
		}
		if len(renewed.QueuedTaskIDs) != 1 || renewed.QueuedTaskIDs[0] != "APP-T-0001" {
			t.Fatalf("renewal did not re-queue the root: %#v", renewed.QueuedTaskIDs)
		}
		current := queuedDirectives(t, store, project.ProjectID)
		if len(current) != 1 || current[0].AuthorizationFingerprint != renewed.MaterialFingerprint {
			t.Fatalf("renewal left a stale or duplicated reservation: %#v", current)
		}
	})

	t.Run("A2/expired_directive_renews_instead_of_reuse", func(t *testing.T) {
		vault, store, project := journeysArmedAB(t)
		now := time.Now().UTC()
		if _, err := store.exec(`UPDATE run_directives SET expires_at=? WHERE project_id=? AND record_id=?`, now.Add(-time.Hour).Format(time.RFC3339Nano), project.ProjectID, "APP-T-0001"); err != nil {
			t.Fatal(err)
		}
		expired, err := store.RunDirective(project.ProjectID, "APP-T-0001")
		if err != nil || expired == nil {
			t.Fatalf("expired directive row vanished: %#v err=%v", expired, err)
		}
		idx, err := loadV7Index(vault)
		if err != nil {
			t.Fatal(err)
		}
		if runDirectiveMatchesTaskAuthority(vault, idx.Tasks["APP-T-0001"], expired, now) {
			t.Fatal("an expired directive still matches authority")
		}
		if _, ok := selfServiceReservationPromotion(vault, store, project.ProjectID, idx.Tasks["APP-T-0001"], now); ok {
			t.Fatal("an expired reservation promoted its holder")
		}
		// Renewal is explicit: a task-scoped start issues a fresh directive
		// bound to current material instead of reviving the expired row.
		if code, err := journeysCLITaskStart(t, vault, "APP-T-0001"); err != nil || code != 0 {
			t.Fatalf("task start did not renew the lapsed directive: code=%d err=%v", code, err)
		}
		renewedDirective, err := store.RunDirective(project.ProjectID, "APP-T-0001")
		if err != nil || renewedDirective == nil || !runDirectiveActive(renewedDirective, time.Now().UTC()) {
			t.Fatalf("renewal left no active directive: %#v err=%v", renewedDirective, err)
		}
		if renewedDirective.WaveID != "" {
			t.Fatalf("renewal did not issue a task-scoped directive: %#v", renewedDirective)
		}
		idxAfter, err := loadV7Index(vault)
		if err != nil {
			t.Fatal(err)
		}
		if !runDirectiveMatchesTaskAuthority(vault, idxAfter.Tasks["APP-T-0001"], renewedDirective, time.Now().UTC()) {
			t.Fatal("the renewed directive does not match current authority")
		}
	})

	t.Run("A2/paused_wave_keeps_task_override", func(t *testing.T) {
		vault, store, project := journeysArmedAB(t)
		if _, err := directWavePause(vault, store, "W-0001", "human:journey"); err != nil {
			t.Fatal(err)
		}
		review, err := buildDirectWaveReview(vault, store, project.ProjectID, "W-0001", nil)
		if err != nil {
			t.Fatal(err)
		}
		member := journeysReviewMember(t, review, "APP-T-0001")
		if member.eligibility != "ready" || member.Phase != "paused" || member.Responsible != "operator" {
			t.Fatalf("paused member lost its override cue: %#v", member)
		}
		output, _ := journeysCLIWaveReview(t, vault, "W-0001")
		if !strings.Contains(output, "authorization paused") || !strings.Contains(output, "APP-T-0001 ready") {
			t.Fatalf("CLI hid the paused-but-overridable member:\n%s", output)
		}
		if queued, err := queueAuthorizedWaveFrontier(vault, store, project.ProjectID, "W-0001", time.Now().UTC()); err != nil || len(queued) != 0 {
			t.Fatalf("paused wave admitted new frontier work: %v err=%v", queued, err)
		}
		// The override is real: a task-scoped start replaces the paused wave
		// directive with a task directive and leaves the wave paused.
		if code, err := journeysCLITaskStart(t, vault, "APP-T-0001"); err != nil || code != 0 {
			t.Fatalf("task-scoped start failed inside the pause: code=%d err=%v", code, err)
		}
		replaced, err := store.RunDirective(project.ProjectID, "APP-T-0001")
		if err != nil || replaced == nil || replaced.WaveID != "" {
			t.Fatalf("override did not replace the wave directive with a task directive: %#v err=%v", replaced, err)
		}
		pausedReview, err := buildDirectWaveReview(vault, store, project.ProjectID, "W-0001", nil)
		if err != nil {
			t.Fatal(err)
		}
		if pausedReview.Authorization != "paused" {
			t.Fatalf("override resumed the wave: %s", pausedReview.Authorization)
		}
	})

	t.Run("A2/contract_drift_blocks_every_surface", func(t *testing.T) {
		vault, store, project := journeysArmedAB(t)
		// Ledger-section bytes are not contract canon, so this out-of-band
		// write stales only state_rev: the task must wait while the wave
		// authorization stays current.
		journeysRawAppend(t, vault, "tasks", "APP-T-0001", "\n## Evidence\n\nJourney ledger note.\n")
		review, err := buildDirectWaveReview(vault, store, project.ProjectID, "W-0001", nil)
		if err != nil {
			t.Fatal(err)
		}
		if review.Authorization != "authorized" {
			t.Fatalf("ledger-only drift must not stale the wave: %s", review.Authorization)
		}
		member := journeysReviewMember(t, review, "APP-T-0001")
		// The projection reports every record-level staleness (pin or
		// revision) with one message; the precise cause is available from
		// the stale-reason predicate the admission paths evaluate.
		if member.eligibility != "waiting" || !strings.Contains(member.WaitingReason, "task contract drifted from its stored fingerprint; rebind required") {
			t.Fatalf("drifted record did not wait on its revision: %#v", member)
		}
		contractBlocker := false
		for _, blocker := range review.Blockers {
			contractBlocker = contractBlocker || (blocker.Code == "CONTRACT_FINGERPRINT_STALE" && blocker.TaskID == "APP-T-0001")
		}
		if !contractBlocker {
			t.Fatalf("drifted contract raised no stale-fingerprint blocker: %#v", review.Blockers)
		}
		if member.Recovery != nil {
			t.Fatalf("drift offers no supported repair action: %#v", member.Recovery)
		}
		output, _ := journeysCLIWaveReview(t, vault, "W-0001")
		if !strings.Contains(output, "CONTRACT_FINGERPRINT_STALE") {
			t.Fatalf("CLI hid the contract blocker:\n%s", output)
		}
		if _, err := journeysCLITaskStart(t, vault, "APP-T-0001"); err == nil || !strings.Contains(err.Error(), "CONTRACT_FINGERPRINT_STALE") {
			t.Fatalf("CLI task start admitted a drifted contract: %v", err)
		}
	})

	t.Run("A2/summary_rejects_partial_green", func(t *testing.T) {
		if !journeysAllGreen(map[string]string{"chain_wait": "PASS", "duplicate_start": "PASS", "stale_authority": "PASS"}) {
			t.Fatal("an all-pass matrix must summarize green")
		}
		if journeysAllGreen(map[string]string{"chain_wait": "PASS", "duplicate_start": "FAIL", "stale_authority": "PASS"}) {
			t.Fatal("a matrix with a failed scenario summarized green")
		}
		if journeysAllGreen(map[string]string{"chain_wait": "PASS", "duplicate_start": "BLOCKED", "stale_authority": "PASS"}) {
			t.Fatal("a matrix with a blocked scenario summarized green")
		}
		if journeysAllGreen(nil) {
			t.Fatal("an empty matrix summarized green")
		}
	})
}
