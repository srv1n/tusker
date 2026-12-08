package main

import (
	"strings"
	"testing"
)

func TestDirectWaveRemovalFixtureJourneyUsesNoPlanFile(t *testing.T) {
	vault := v7DirectTestVault(t)
	request := writeDirectIntakeRequest(t, vault, map[string]any{
		"schema":      "tusker.wave-authoring/v1",
		"request_key": "removal-journey",
		"title":       "Removal journey",
		"outcome":     "Direct create/read/update/review/packet works with no plan file.",
		"tasks": []map[string]any{
			{"key": "root", "title": "Removal root", "work_level": "light", "owned_paths": []string{"src/root"}, "body": "# Removal root\n\n## Intent\n\nProve direct authoring.\n\n## Acceptance\n\n| ID | Outcome |\n| --- | --- |\n| A1 | Works. |\n"},
			{"key": "leaf", "title": "Removal leaf", "work_level": "light", "owned_paths": []string{"src/leaf"}, "dependencies": []map[string]any{{"task": "root", "kind": "hard"}}, "body": "# Removal leaf\n\n## Intent\n\nFollow the root.\n\n## Acceptance\n\n| ID | Outcome |\n| --- | --- |\n| A1 | Works. |\n"},
		},
	})
	if err := waveV7CreateCmd(Args{"vault": vault, "file": request, "quiet": "true"}); err != nil {
		t.Fatal(err)
	}
	idx := mustIndex(t, vault)
	wave, ok := idx.Waves["W-0001"]
	if !ok {
		t.Fatalf("direct authoring created no wave: %#v", idx.Waves)
	}
	if stringField(wave.Data, "authorization") == "armed" {
		t.Fatal("creation armed the wave; creation must be inert")
	}
	if len(idx.Tasks) != 2 {
		t.Fatalf("direct authoring created %d tasks, want 2", len(idx.Tasks))
	}
	for id, task := range idx.Tasks {
		packet := v7Packet(vault, task, idx, "agent")
		if !strings.Contains(packet, "## Intent") {
			t.Fatalf("packet for %s lost the authored body", id)
		}
	}
	if err := waveReviewCmd(Args{"vault": vault, "_pos0": "W-0001", "quiet": "true"}); err != nil {
		t.Fatalf("direct wave review failed with no plan file: %v", err)
	}
}
