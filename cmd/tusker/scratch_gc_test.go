package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newScratchVault builds the minimum layout vaultAuthorizesDeletion accepts.
func newScratchVault(t *testing.T) string {
	t.Helper()
	vault := filepath.Join(t.TempDir(), "vault")
	if err := ensureDir(filepath.Join(vault, "work", "tasks")); err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(vault, "WORKFLOW.md"), "# workflow\n"); err != nil {
		t.Fatal(err)
	}
	return vault
}

// backdateTree stamps every path beneath root (children first) so the entry's
// newest mtime is `age` old.
func backdateTree(t *testing.T, root string, age time.Duration) {
	t.Helper()
	stamp := time.Now().Add(-age)
	var paths []string
	if err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, p)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := len(paths) - 1; i >= 0; i-- {
		if err := os.Chtimes(paths[i], stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
}

// seedAgedScratch creates <vault>/scratch/<name>/blob.bin with the given body
// and backdates the entry.
func seedAgedScratch(t *testing.T, vault, name string, age time.Duration) string {
	t.Helper()
	return seedAgedScratchBody(t, vault, name, "scratch exhaust\n", age)
}

func seedAgedScratchBody(t *testing.T, vault, name, body string, age time.Duration) string {
	t.Helper()
	dir := filepath.Join(vault, "scratch", name)
	if err := ensureDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(dir, "blob.bin"), body); err != nil {
		t.Fatal(err)
	}
	backdateTree(t, dir, age)
	return dir
}

func seedReleasedScratchTask(t *testing.T, vault, id string, age time.Duration) {
	t.Helper()
	writeDirectTaskBody(t, vault, id, "", map[string]any{"status": "done", "closed_at": time.Now().Add(-age).UTC().Format(time.RFC3339)}, "")
}

func TestScratchGCAppliesWithYes(t *testing.T) {
	vault := newScratchVault(t)
	seedReleasedScratchTask(t, vault, "APP-T-0001", 30*24*time.Hour)
	stale := seedAgedScratch(t, vault, "APP-T-0001", 30*24*time.Hour)

	if err := scratchGCCmd(Args{"vault": vault, "quiet": "true", "yes": "true"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted, got err=%v", stale, err)
	}
}

func TestScratchGCSparesFreshEntries(t *testing.T) {
	vault := newScratchVault(t)
	freshTask := seedAgedScratch(t, vault, "fresh-task-output", time.Hour)
	seedReleasedScratchTask(t, vault, "APP-T-0001", 6*24*time.Hour)
	seedReleasedScratchTask(t, vault, "APP-T-0002", 30*24*time.Hour)
	freshNamed := seedAgedScratch(t, vault, "APP-T-0001", 6*24*time.Hour)
	stale := seedAgedScratch(t, vault, "APP-T-0002", 30*24*time.Hour)

	if err := scratchGCCmd(Args{"vault": vault, "quiet": "true", "yes": "true"}); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{freshTask, freshNamed} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("expected %s to survive: %v", dir, err)
		}
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted, got err=%v", stale, err)
	}

	// --ttl overrides the 7-day default and now takes the 6-day entry.
	if err := scratchGCCmd(Args{"vault": vault, "quiet": "true", "yes": "true", "ttl": "3"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(freshNamed); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted under --ttl 3, got err=%v", freshNamed, err)
	}
	if _, err := os.Stat(freshTask); err != nil {
		t.Fatalf("expected %s to survive --ttl 3: %v", freshTask, err)
	}
}

func TestScratchGCRejectsOverflowTTL(t *testing.T) {
	vault := newScratchVault(t)
	fresh := seedAgedScratch(t, vault, "APP-T-0003", time.Hour)

	// 106752 days overflows an int64 nanosecond Duration and would wrap the
	// cutoff into the future, making every entry look stale.
	if err := scratchGCCmd(Args{"vault": vault, "quiet": "true", "yes": "true", "ttl": "106752"}); err == nil {
		t.Fatal("expected an overflowing --ttl to be rejected")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("expected %s to survive a rejected --ttl: %v", fresh, err)
	}
}

func TestScratchGCRejectsMalformedYes(t *testing.T) {
	vault := newScratchVault(t)
	stale := seedAgedScratch(t, vault, "old-render", 30*24*time.Hour)

	if err := scratchGCCmd(Args{"vault": vault, "quiet": "true", "yes": "definitely-not"}); err == nil {
		t.Fatal("expected a malformed --yes to be rejected")
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("expected %s to survive a malformed --yes: %v", stale, err)
	}
}

func TestScratchGCRefusesNonVault(t *testing.T) {
	dir := t.TempDir()
	if err := ensureDir(filepath.Join(dir, "work")); err != nil {
		t.Fatal(err)
	}
	stale := seedAgedScratchBody(t, dir, "old-render", "payload\n", 30*24*time.Hour)

	err := scratchGCCmd(Args{"vault": dir, "quiet": "true", "yes": "true"})
	if err == nil || !strings.Contains(err.Error(), "not a recognized Tusker vault") {
		t.Fatalf("expected a non-vault refusal, got %v", err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatalf("expected %s to survive outside a vault: %v", stale, err)
	}
}

func TestScratchGCReportsPartialFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	vault := newScratchVault(t)
	seedReleasedScratchTask(t, vault, "APP-T-0001", 30*24*time.Hour)
	seedReleasedScratchTask(t, vault, "APP-T-0002", 30*24*time.Hour)
	big := seedAgedScratchBody(t, vault, "APP-T-0001", strings.Repeat("x", 8192), 30*24*time.Hour)
	locked := seedAgedScratchBody(t, vault, "APP-T-0002", "small\n", 30*24*time.Hour)

	inner := filepath.Join(locked, "inner")
	if err := ensureDir(inner); err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(inner, "pinned.bin"), "pinned\n"); err != nil {
		t.Fatal(err)
	}
	backdateTree(t, locked, 30*24*time.Hour)
	// Read+execute only: the tree can still be walked, but nothing inside can
	// be unlinked, so RemoveAll fails partway through the sweep.
	if err := os.Chmod(inner, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(inner, 0o700)

	err := scratchGCCmd(Args{"vault": vault, "quiet": "true", "yes": "true"})
	if err == nil {
		t.Fatal("expected the failed removal to surface as an error")
	}
	typed, ok := err.(*TuskerError)
	if !ok {
		t.Fatalf("expected a TuskerError, got %T", err)
	}
	if !strings.Contains(typed.Path, "APP-T-0002") {
		t.Fatalf("expected the failing path to be reported, got %q", typed.Path)
	}
	context, ok := typed.Context.(map[string]any)
	if !ok {
		t.Fatalf("expected outcome context, got %T", typed.Context)
	}
	deleted, ok := context["deleted"].([]map[string]any)
	if !ok || len(deleted) != 1 || deleted[0]["name"] != "APP-T-0001" {
		t.Fatalf("expected big-render reported as deleted, got %v", context["deleted"])
	}
	if _, err := os.Stat(big); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be deleted before the failure, got err=%v", big, err)
	}
	if _, err := os.Stat(locked); err != nil {
		t.Fatalf("expected %s to survive the failed removal: %v", locked, err)
	}
}

// Budget pressure reclaims released task scratch, never open tasks or fresh data.
func TestScratchGCEvictsOverBudget(t *testing.T) {
	vault := pickupV7TestVault(t)
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Open work", "risk": "low", "priority": "p1", "owned-paths": "src", "v7": "true"}, newV7Task)
	sized := func(name string, size int64, age time.Duration) string {
		dir := seedAgedScratch(t, vault, name, age)
		if err := os.Truncate(filepath.Join(dir, "blob.bin"), size); err != nil {
			t.Fatal(err)
		}
		backdateTree(t, dir, age)
		return dir
	}
	openTask := sized("APP-T-0001", 150<<20, 3*time.Hour)
	seedReleasedScratchTask(t, vault, "APP-T-0002", 2*time.Hour)
	dump := sized("APP-T-0002", 150<<20, 2*time.Hour)
	unknown := sized("acts-registry", 150<<20, 3*24*time.Hour)
	writing := sized("still-writing", 1<<10, time.Minute)
	olderSmall := sized("older-notes", 1<<10, 48*time.Hour)

	if err := scratchGCCmd(Args{"vault": vault, "quiet": "true", "yes": "true"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dump); !os.IsNotExist(err) {
		t.Fatalf("expected the over-budget dump %s to be evicted, got err=%v", dump, err)
	}
	for _, dir := range []string{openTask, unknown, writing, olderSmall} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("expected %s to survive budget eviction: %v", dir, err)
		}
	}
}

// Hand-named folders and loose files go once idle; open tasks, pinned tasks and
// fresh entries stay. The plan names the reason for each.
func TestScratchGCReclaimsHandNamedAndLooseFiles(t *testing.T) {
	vault := pickupV7TestVault(t)
	mustRunPickupTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Open work", "risk": "low", "priority": "p1", "owned-paths": "src", "v7": "true"}, newV7Task)
	openTask := seedAgedScratch(t, vault, "APP-T-0001", 30*24*time.Hour)
	oldLane := seedAgedScratch(t, vault, "night-fixes", 30*24*time.Hour)
	freshLane := seedAgedScratch(t, vault, "lane-b", 2*24*time.Hour)
	loose := func(name string, age time.Duration) string {
		path := filepath.Join(vault, "scratch", name)
		if err := writeText(path, "log\n"); err != nil {
			t.Fatal(err)
		}
		stamp := time.Now().Add(-age)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		return path
	}
	oldLoose, freshLoose := loose("a1.log", 2*24*time.Hour), loose("b.log", time.Hour)

	entries, err := scanScratchEntries(vault)
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err := planScratchReclaim(vault, entries, defaultScratchTTLDays*24*time.Hour, defaultScratchBudgetBytes, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[string]string{}
	for _, entry := range plan {
		reasons[entry.Name] = entry.Reason
	}
	if len(reasons) != 2 || reasons["night-fixes"] != scratchReasonHandNamed || reasons["a1.log"] != scratchReasonLooseFile {
		t.Fatalf("unexpected plan reasons: %v", reasons)
	}

	if err := scratchGCCmd(Args{"vault": vault, "quiet": "true", "yes": "true"}); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{oldLane, oldLoose} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be reclaimed, got err=%v", gone, err)
		}
	}
	for _, kept := range []string{openTask, freshLane, freshLoose} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to stay: %v", kept, err)
		}
	}
}
