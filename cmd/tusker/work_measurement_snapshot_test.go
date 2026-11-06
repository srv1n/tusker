package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestWorkMeasurementPrivateSnapshotPreservesSourceAndCleansUp(t *testing.T) {
	root, writer := workMeasurementFixture(t)
	if err := writer.SetSetting("private-copy", "wal-visible"); err != nil {
		t.Fatal(err)
	}
	before := workMeasurementFingerprint(t, root)
	store, cleanup, err := openWorkMeasurementSnapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	scratch := store.stateRoot
	if scratch == root {
		t.Fatal("source database opened directly")
	}
	if info, err := os.Stat(scratch); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("scratch permissions: %v %v", info, err)
	}
	attempts, err := store.ListAttemptsForRun("selected", "APP-T-0001")
	if err != nil || len(attempts) != 5 {
		t.Fatalf("WAL content missing: %d %v", len(attempts), err)
	}
	if !reflect.DeepEqual(before, workMeasurementFingerprint(t, root)) {
		t.Fatal("snapshot altered source SQLite files")
	}
	cleanup()
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Fatalf("private copy retained: %v", err)
	}
}

func TestWorkMeasurementPrivateSnapshotRejectsRaceAndBounds(t *testing.T) {
	root, writer := workMeasurementFixture(t)
	scratchParent := t.TempDir()
	t.Setenv("TMPDIR", scratchParent)
	_, cleanup, err := openWorkMeasurementSnapshotWithLimit(root, 1, nil)
	cleanup()
	if err == nil || !strings.Contains(err.Error(), "runtime_snapshot_byte_bound_reached") {
		t.Fatalf("missing bound diagnostic: %v", err)
	}
	_, cleanup, err = openWorkMeasurementSnapshotWithLimit(root, workMeasurementSnapshotLimit, func() {
		if e := writer.SetSetting("snapshot-race", "new-write-after-copy"); e != nil {
			t.Fatal(e)
		}
	})
	cleanup()
	if err == nil || !strings.Contains(err.Error(), "runtime_snapshot_source_changed") {
		t.Fatalf("concurrent WAL write accepted: %v", err)
	}
	entries, e := os.ReadDir(scratchParent)
	if e != nil || len(entries) != 0 {
		t.Fatalf("failed snapshot leaked private files: %v %v", entries, e)
	}
}

func TestWorkMeasurementPrivateSnapshotRejectsRedirectedSource(t *testing.T) {
	root, writer := workMeasurementFixture(t)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	external := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(external, []byte("outside source"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(root, "daemon.db-shm")); err != nil {
		t.Fatal(err)
	}
	_, cleanup, err := openWorkMeasurementSnapshot(root)
	cleanup()
	if err == nil || !strings.Contains(err.Error(), "runtime_snapshot_unsafe_source") {
		t.Fatalf("symlink source accepted: %v", err)
	}
}
