package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureWorkspaceMountRepairsHistoricalTuskerSymlink(t *testing.T) {
	tempRoot := t.TempDir()
	repo := filepath.Join(tempRoot, "repo")
	tracker := filepath.Join(repo, ".tusker")
	mountPath := filepath.Join(tempRoot, "work", "repo")
	if err := os.MkdirAll(tracker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(mountPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(repo, "tusker"), mountPath); err != nil {
		t.Fatal(err)
	}

	if err := ensureWorkspaceMount(mountPath, tracker, false); err == nil {
		t.Fatal("expected foreign historical symlink repair to require force")
	}
	if err := ensureWorkspaceMount(mountPath, tracker, true); err != nil {
		t.Fatal(err)
	}

	assertSymlinkTarget(t, mountPath, tracker)
}

func assertSymlinkTarget(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	info, err := os.Lstat(linkPath)
	if err != nil {
		t.Fatalf("expected symlink at %s: %v", linkPath, err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink at %s", linkPath)
	}
	target, err := os.Readlink(linkPath)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(linkPath), target)
	}
	assertEqual(t, canonicalPath(targetPath), canonicalPath(target), "symlink target")
}
