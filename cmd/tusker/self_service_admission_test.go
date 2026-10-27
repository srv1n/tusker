package main

import (
	"testing"
)

// selfServiceArmedABFixture authors a concurrency-1 armed A->B wave with
// canonical backlog/held member state and returns the wave authority.
func selfServiceArmedABFixture(t *testing.T) (vault string, store *RuntimeStore, project RegisteredProject, fingerprint, authorizedAt string) {
	t.Helper()
	vault, store, project = autonomousWaveFixture(t, []string{"APP-T-0001", "APP-T-0002"}, map[string]any{"concurrency": 1})
	writeDirectTask(t, vault, "APP-T-0001", "W-0001", map[string]any{"owned_paths": []any{"src"}})
	writeDirectTask(t, vault, "APP-T-0002", "W-0001", map[string]any{"dependencies": []any{"APP-T-0001:hard"}})
	if err := store.SetProjectEnabled(project.ProjectID, true); err != nil {
		t.Fatal(err)
	}
	result, err := directWaveStart(vault, store, "W-0001", "human:sarav")
	if err != nil {
		t.Fatal(err)
	}
	if result.Authorization != "authorized" || len(result.QueuedTaskIDs) != 1 || result.QueuedTaskIDs[0] != "APP-T-0001" {
		t.Fatalf("start did not queue exactly the armed root: %#v", result)
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	wave := idx.Waves["W-0001"]
	return vault, store, project, stringField(wave.Data, "authorization_fingerprint"), stringField(wave.Data, "authorized_at")
}
