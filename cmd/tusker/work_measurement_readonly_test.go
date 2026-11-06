package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// A read-only SQL connection is not by itself proof of a byte-preserving read:
// WAL readers may acquire SHM read marks or rebuild a missing WAL index. Keep
// the writer open and idle so unrelated writer activity cannot explain a diff.
func TestWorkMeasurementReadOnlyPreservesActiveWALFiles(t *testing.T) {
	root, writer := workMeasurementFixture(t)
	if _, err := writer.exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	if err := writer.SetSetting("wal-observation-sentinel", "visible-in-live-wal"); err != nil {
		t.Fatal(err)
	}
	wal, err := os.Stat(filepath.Join(root, "daemon.db-wal"))
	if err != nil || wal.Size() == 0 {
		t.Fatalf("fixture needs active WAL: %v", err)
	}
	before := workMeasurementFingerprint(t, root)
	result, err := CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: root, ProjectID: "selected", TaskIDs: []string{"APP-T-0001"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Tasks) != 1 || len(result.Tasks[0].Attempts) != 5 {
		t.Fatalf("live WAL attempt rows not read: %+v", result)
	}
	if after := workMeasurementFingerprint(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("read-only collection changed active SQLite files; before=%v after=%v", before, after)
	}
}

func TestWorkMeasurementReadOnlyMissingSHMDoesNotCreateSidecars(t *testing.T) {
	source, writer := workMeasurementFixture(t)
	if _, err := writer.exec("PRAGMA wal_autocheckpoint=0"); err != nil {
		t.Fatal(err)
	}
	if err := writer.SetSetting("wal-observation-sentinel", "visible-in-copied-wal"); err != nil {
		t.Fatal(err)
	}
	// Copy the idle writer's DB and WAL, but deliberately omit its SHM. Never
	// unlink sidecars belonging to a live connection. This isolated pair models
	// an interrupted writer whose WAL index disappeared before a diagnostic read.
	root := t.TempDir()
	for _, name := range []string{"daemon.db", "daemon.db-wal"} {
		data, err := os.ReadFile(filepath.Join(source, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	before := workMeasurementFingerprint(t, root)
	result, err := CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: root, ProjectID: "selected", TaskIDs: []string{"APP-T-0001"}})
	if err != nil {
		t.Fatal(err)
	}
	if after := workMeasurementFingerprint(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("read-only collection rebuilt or changed SQLite sidecars; before=%v after=%v", before, after)
	}
	// Either a safe read containing WAL rows or an explicit unavailable result
	// is allowed. Silently reading the checkpointed DB while ignoring WAL is not.
	if len(result.Diagnostics) == 0 && (len(result.Tasks) != 1 || len(result.Tasks[0].Attempts) != 5) {
		t.Fatalf("missing SHM lost WAL rows without diagnostic: %+v", result)
	}
}
