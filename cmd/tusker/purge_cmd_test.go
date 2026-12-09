package main

import (
	"crypto/sha256"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writePurgeGate(t *testing.T, vault, id, status string, blocks ...string) {
	t.Helper()
	list := ""
	for _, block := range blocks {
		list += "  - " + block + "\n"
	}
	content := "---\nschema: \"tusker.gate/v1\"\nkind: \"gate\"\nid: \"" + id + "\"\nproject: \"vault\"\ntitle: \"Gate " + id + "\"\ngate_kind: \"signoff\"\nstatus: \"" + status + "\"\nowner: \"human:sarav\"\naction: \"Sign off\"\nblocking: false\nblocks:\n" + list + "---\n\n# " + id + "\n"
	if err := writeText(filepath.Join(vault, "work", "gates", id+".md"), content); err != nil {
		t.Fatal(err)
	}
}

func writePurgeEscalation(t *testing.T, vault, id, task string) {
	t.Helper()
	content := "---\nschema: \"tusker.escalation/v7\"\nkind: \"escalation\"\nid: \"" + id + "\"\nproject: \"vault\"\nseverity: \"P2\"\nstatus: \"open\"\ntask: \"" + task + "\"\nsource: \"test\"\nreason: \"stuck\"\ndescription: \"Stuck on " + task + "\"\ncreated_at: \"2026-01-01T00:00:00Z\"\ncreated_by: \"agent:test\"\n---\n\n# " + id + "\n"
	if err := writeText(filepath.Join(vault, "work", "escalations", id+".md"), content); err != nil {
		t.Fatal(err)
	}
}

// archivePurgeFixture moves a work/ record into archive/<month>/.
func archivePurgeFixture(t *testing.T, vault, kind, id string) {
	t.Helper()
	dir := filepath.Join(vault, archiveDirName, "2026-10")
	if err := ensureDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(vault, "work", kind, id+".md"), filepath.Join(dir, id+".md")); err != nil {
		t.Fatal(err)
	}
}

func appendPurgeProse(t *testing.T, vault, id, prose string) {
	t.Helper()
	path := filepath.Join(vault, "work", "tasks", id+".md")
	raw, err := readText(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeText(path, raw+"\n"+prose+"\n"); err != nil {
		t.Fatal(err)
	}
}

// purgeFixtureVault: cancelled PRG-T-0002 (wave W-0001 with live PRG-T-0001),
// cancelled PRG-T-0003 (alone in W-0002), cancelled PRG-T-0005 and its wave
// W-0004 in the archive, a done PRG-T-0006, gates and escalations on both
// live and cancelled tasks.
func purgeFixtureVault(t *testing.T) string {
	t.Helper()
	vault := lifecycleFixtureVault(t)
	writeLifecycleTask(t, vault, "PRG-T-0001", "backlog", 2, "wave: \"W-0001\"\ndependencies:\n  - \"PRG-T-0002:hard\"\n  - \"PRG-T-0006\"\ngates:\n  - \"PRG-G-0002\"\n")
	appendPurgeProse(t, vault, "PRG-T-0001", "Unblocked once PRG-T-0002 lands; see PRG-T-0003.")
	writeLifecycleTask(t, vault, "PRG-T-0002", "cancelled", 40, "wave: \"W-0001\"\n")
	writeLifecycleTask(t, vault, "PRG-T-0003", "cancelled", 40, "wave: \"W-0002\"\n")
	writeLifecycleTask(t, vault, "PRG-T-0005", "cancelled", 90, "wave: \"W-0004\"\n")
	writeLifecycleTask(t, vault, "PRG-T-0006", "done", 10, "")
	writeLifecycleWave(t, vault, "W-0001", "open", 2, "PRG-T-0001", "PRG-T-0002")
	writeLifecycleWave(t, vault, "W-0002", "open", 2, "PRG-T-0003")
	writeLifecycleWave(t, vault, "W-0004", "landed", 80, "PRG-T-0005")
	archivePurgeFixture(t, vault, "tasks", "PRG-T-0005")
	archivePurgeFixture(t, vault, "waves", "W-0004")
	writePurgeGate(t, vault, "PRG-G-0001", "open", "PRG-T-0003") // only a purged task
	writePurgeGate(t, vault, "PRG-G-0002", "open", "PRG-T-0001") // live task
	writePurgeGate(t, vault, "PRG-G-0003", "open", "PRG-T-0001", "PRG-T-0002")
	writePurgeEscalation(t, vault, "ESC-0001", "PRG-T-0002")
	writePurgeEscalation(t, vault, "ESC-0002", "PRG-T-0001")
	return vault
}

func runPurge(t *testing.T, vault string, extra Args) (string, error) {
	t.Helper()
	args := Args{"vault": vault, "by": "human:test", "local": "true"}
	for k, v := range extra {
		args[k] = v
	}
	var err error
	out := captureStdout(t, func() { err = purgeCmd(args) })
	return out, err
}

func purgeTreeHash(t *testing.T, root string) map[string][sha256.Size]byte {
	t.Helper()
	out := map[string][sha256.Size]byte{}
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			if raw, err := os.ReadFile(path); err == nil {
				out[path] = sha256.Sum256(raw)
			}
		}
		return nil
	})
	return out
}

// TestPurgeCascadesFromCancelledTasks: purging cancelled tasks removes them
// from waves, deletes emptied waves, gates and escalations that point only at
// them, drops dependency edges, purges the archive copy, leaves an open gate
// on a live task and a live task's prose alone, and leaves the vault with no
// dangling references.
func TestPurgeCascadesFromCancelledTasks(t *testing.T) {
	vault := purgeFixtureVault(t)
	out, err := runPurge(t, vault, nil)
	if err != nil {
		t.Fatalf("purge: %v\n%s", err, out)
	}
	for _, gone := range []string{
		"work/tasks/PRG-T-0002.md", "work/tasks/PRG-T-0003.md", archiveDirName + "/2026-10/PRG-T-0005.md",
		"work/waves/W-0002.md", archiveDirName + "/2026-10/W-0004.md",
		"work/gates/PRG-G-0001.md", "work/escalations/ESC-0001.md",
	} {
		if fileExists(filepath.Join(vault, filepath.FromSlash(gone))) {
			t.Errorf("%s should be deleted", gone)
		}
	}
	for _, kept := range []string{
		"work/tasks/PRG-T-0001.md", "work/tasks/PRG-T-0006.md", "work/waves/W-0001.md",
		"work/gates/PRG-G-0002.md", "work/gates/PRG-G-0003.md", "work/escalations/ESC-0002.md",
	} {
		if !fileExists(filepath.Join(vault, filepath.FromSlash(kept))) {
			t.Errorf("%s should be kept", kept)
		}
	}

	live := walkthroughNote(t, vault, "PRG-T-0001")
	if deps := normalizeList(live.Data["dependencies"]); len(deps) != 1 || deps[0] != "PRG-T-0006" {
		t.Errorf("dependencies = %v, want only PRG-T-0006", deps)
	}
	if !strings.Contains(live.Body, "Unblocked once PRG-T-0002 lands; see PRG-T-0003.") {
		t.Errorf("a live task's prose must not be rewritten:\n%s", live.Body)
	}
	wave, err := resolveV7Note(vault, "W-0001", "wave")
	if err != nil {
		t.Fatal(err)
	}
	if members := normalizeList(wave.Data["members"]); len(members) != 1 || members[0] != "PRG-T-0001" {
		t.Errorf("W-0001 members = %v, want only PRG-T-0001", members)
	}
	gate, err := resolveV7Note(vault, "PRG-G-0003", "gate")
	if err != nil {
		t.Fatal(err)
	}
	if blocks := normalizeList(gate.Data["blocks"]); len(blocks) != 2 {
		t.Errorf("an open gate that touches a live task must not be rewritten: blocks = %v", blocks)
	}

	errs, _, _, _, err := collectValidationIssues(vault, Args{"vault": vault})
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range errs {
		if issue.Code == "WAVE_UNKNOWN_MEMBER" || issue.Code == "ESCALATION_UNKNOWN_TASK" {
			t.Errorf("dangling reference after purge: %s", formatIssue(issue))
		}
	}
	for _, want := range []string{"3 tasks", "2 waves deleted (1 trimmed)", "1 gates deleted", "1 escalations", "1 dependency edges removed"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
}

// TestPurgeTombstonesKeepIDsUnused: the tombstone file has one line per purged
// ID and task, wave and escalation allocation skips them, even when the
// highest ID was the one purged.
func TestPurgeTombstonesKeepIDsUnused(t *testing.T) {
	vault := lifecycleFixtureVault(t)
	writeLifecycleTask(t, vault, "PRG-T-0001", "done", 10, "")
	writeLifecycleTask(t, vault, "PRG-T-0009", "cancelled", 40, "wave: \"W-0003\"\n")
	writeLifecycleWave(t, vault, "W-0003", "open", 2, "PRG-T-0009")
	writePurgeEscalation(t, vault, "ESC-0004", "PRG-T-0009")
	if _, err := runPurge(t, vault, Args{"reason": "obsolete\tline two\nline three"}); err != nil {
		t.Fatal(err)
	}
	raw, err := readText(filepath.Join(vault, archiveDirName, "purged.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(raw), "\n")
	if len(rows) != 3 {
		t.Fatalf("tombstones = %d rows, want task, wave and escalation:\n%s", len(rows), raw)
	}
	for _, row := range rows {
		if cols := strings.Split(row, "\t"); len(cols) != 6 {
			t.Fatalf("tombstone row has %d columns, want 6: %q", len(cols), row)
		}
	}
	if !strings.Contains(raw, "PRG-T-0009\tTask PRG-T-0009\t") {
		t.Fatalf("task tombstone lacks id and title:\n%s", raw)
	}
	if !strings.Contains(raw, "human:test") || !strings.Contains(raw, "obsolete line two line three") {
		t.Fatalf("tombstone lacks actor or one-lined reason:\n%s", raw)
	}
	if fileExists(filepath.Join(vault, "work", "tasks", "PRG-T-0009.md")) {
		t.Fatal("task not deleted")
	}
	if id := nextSafeV7TaskID(vault, "PRG"); id != "PRG-T-0010" {
		t.Errorf("next task ID = %s, want PRG-T-0010 (PRG-T-0009 is purged)", id)
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	if id := nextV7WaveIDFromIndex(idx); id != "W-0004" {
		t.Errorf("next wave ID = %s, want W-0004 (W-0003 is purged)", id)
	}
	if id := nextV7EscalationID(idx); id != "ESC-0005" {
		t.Errorf("next escalation ID = %s, want ESC-0005", id)
	}
}

// TestPurgeRefusesDoneAndOpenStatuses: only cancelled work is purgeable, and a
// done or open task is never selected.
func TestPurgeRefusesDoneAndOpenStatuses(t *testing.T) {
	vault := purgeFixtureVault(t)
	for _, status := range []string{"done", "ready", "backlog", "review", "superseded"} {
		before := purgeTreeHash(t, vault)
		if _, err := runPurge(t, vault, Args{"status": status}); err == nil || !strings.Contains(err.Error(), "only cancelled") {
			t.Errorf("--status %s: err = %v, want a refusal", status, err)
		}
		if after := purgeTreeHash(t, vault); len(after) != len(before) {
			t.Errorf("--status %s changed the vault", status)
		}
	}
	if _, err := runPurge(t, vault, nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"PRG-T-0001", "PRG-T-0006"} {
		if !fileExists(filepath.Join(vault, "work", "tasks", id+".md")) {
			t.Errorf("%s (open or done) was purged", id)
		}
	}
}

// TestPurgeDryRunWritesNothing: a dry run prints counts and samples and
// changes no file, and a real run needs --by.
func TestPurgeDryRunWritesNothing(t *testing.T) {
	vault := purgeFixtureVault(t)
	before := purgeTreeHash(t, vault)
	out, err := runPurge(t, vault, Args{"dry-run": "true", "commit": "true"})
	if err != nil {
		t.Fatal(err)
	}
	if after := purgeTreeHash(t, vault); len(after) != len(before) {
		t.Fatalf("dry run changed the file set: %d -> %d", len(before), len(after))
	} else {
		for path, sum := range before {
			if after[path] != sum {
				t.Fatalf("dry run rewrote %s", path)
			}
		}
	}
	if fileExists(filepath.Join(vault, archiveDirName, "purged.tsv")) {
		t.Fatal("dry run wrote the tombstone file")
	}
	for _, want := range []string{"Would purge 3 tasks", "PRG-T-0002", "W-0002", "PRG-G-0001", "ESC-0001", "PRG-T-0001 -> PRG-T-0002", "Nothing written"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, out)
		}
	}
	args := Args{"vault": vault, "local": "true"}
	if err := purgeCmd(args); err == nil || !strings.Contains(err.Error(), "--by") {
		t.Fatalf("purge without --by: %v", err)
	}
}

// TestPurgeOlderThanKeepsRecentCancellations.
func TestPurgeOlderThanKeepsRecentCancellations(t *testing.T) {
	vault := lifecycleFixtureVault(t)
	writeLifecycleTask(t, vault, "PRG-T-0001", "cancelled", 5, "")
	writeLifecycleTask(t, vault, "PRG-T-0002", "cancelled", 60, "")
	if _, err := runPurge(t, vault, Args{"older-than": "30"}); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(vault, "work", "tasks", "PRG-T-0001.md")) || fileExists(filepath.Join(vault, "work", "tasks", "PRG-T-0002.md")) {
		t.Fatal("--older-than 30 must purge only the 60-day-old cancellation")
	}
}

// TestPurgeTrimsClosedGateButNotOpenOne: a satisfied gate that touches both a
// live and a purged task loses the purged link; the same gate while open is
// not touched.
func TestPurgeTrimsClosedGateButNotOpenOne(t *testing.T) {
	vault := purgeFixtureVault(t)
	writePurgeGate(t, vault, "PRG-G-0004", "satisfied", "PRG-T-0001", "PRG-T-0002")
	if _, err := runPurge(t, vault, nil); err != nil {
		t.Fatal(err)
	}
	gate, err := resolveV7Note(vault, "PRG-G-0004", "gate")
	if err != nil {
		t.Fatal(err)
	}
	if blocks := normalizeList(gate.Data["blocks"]); len(blocks) != 1 || blocks[0] != "PRG-T-0001" {
		t.Fatalf("satisfied gate blocks = %v, want only PRG-T-0001", blocks)
	}
}

// TestPurgeCommitStagesExactlyItsPaths: --commit commits the deleted and
// changed paths and nothing else that is staged or dirty.
func TestPurgeCommitStagesExactlyItsPaths(t *testing.T) {
	slowTest(t)
	vault := purgeFixtureVault(t)
	repo := v7RepoRoot(vault)
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	git("add", "--", "vault")
	git("commit", "-q", "-m", "seed")
	if err := writeText(filepath.Join(repo, "unrelated.txt"), "keep\n"); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "unrelated.txt")
	if _, err := runPurge(t, vault, Args{"commit": "true"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(git("log", "-1", "--format=%s")); !strings.HasPrefix(got, "Purge 3 cancelled tasks") {
		t.Fatalf("last commit = %q", got)
	}
	if staged := strings.TrimSpace(git("diff", "--cached", "--name-only")); staged != "unrelated.txt" {
		t.Fatalf("staged after purge commit = %q, want only unrelated.txt", staged)
	}
	if status := git("status", "--porcelain", "--", "vault/work", "vault/archive"); strings.TrimSpace(status) != "" {
		t.Fatalf("purge left uncommitted vault changes:\n%s", status)
	}
	if !strings.Contains(git("show", "--stat", "--format=", "HEAD"), "purged.tsv") {
		t.Fatal("tombstone file is not in the commit")
	}
}

func TestPurgeForceSkipsValidationButStillCascades(t *testing.T) {
	vault := purgeFixtureVault(t)
	out, err := runPurge(t, vault, Args{"force": "true"})
	if err != nil {
		t.Fatalf("purge --force: %v\n%s", err, out)
	}
	for _, gone := range []string{"work/tasks/PRG-T-0002.md", "work/waves/W-0002.md", "work/escalations/ESC-0001.md"} {
		if fileExists(filepath.Join(vault, filepath.FromSlash(gone))) {
			t.Errorf("%s should be deleted", gone)
		}
	}
	wave, err := resolveV7Note(vault, "W-0001", "wave")
	if err != nil {
		t.Fatal(err)
	}
	if members := normalizeList(wave.Data["members"]); len(members) != 1 || members[0] != "PRG-T-0001" {
		t.Errorf("W-0001 members = %v, want only PRG-T-0001", members)
	}
	if !strings.Contains(out, "3 tasks") {
		t.Errorf("report lacks the task count:\n%s", out)
	}
}

func TestPurgeCommitSkipsAnIgnoredVault(t *testing.T) {
	slowTest(t)
	vault := purgeFixtureVault(t)
	repo := v7RepoRoot(vault)
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	if err := writeText(filepath.Join(repo, ".gitignore"), "vault/\n"); err != nil {
		t.Fatal(err)
	}
	git("add", "--", ".gitignore")
	git("commit", "-q", "-m", "seed")
	if out, err := runPurge(t, vault, Args{"commit": "true", "force": "true"}); err != nil {
		t.Fatalf("purge --commit in a repo that ignores the vault: %v\n%s", err, out)
	}
	if fileExists(filepath.Join(vault, "work", "tasks", "PRG-T-0002.md")) {
		t.Fatal("PRG-T-0002 should be deleted")
	}
	if got := strings.TrimSpace(git("log", "-1", "--format=%s")); got != "seed" {
		t.Fatalf("nothing tracked changed, but HEAD is %q", got)
	}
}
