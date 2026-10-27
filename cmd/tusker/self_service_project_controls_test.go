package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func snapshotWaveAuthorizations(t *testing.T, vault string, waveIDs []string) string {
	t.Helper()
	var parts []string
	for _, id := range waveIDs {
		raw, err := readText(filepath.Join(vault, "work", "waves", id+".md"))
		if err != nil {
			t.Fatal(err)
		}
		data, _, err := parseFrontmatter(raw)
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, id+"="+stringField(data, "authorization")+"/"+stringField(data, "authorization_fingerprint"))
	}
	return strings.Join(parts, ";")
}

func snapshotTaskStatuses(t *testing.T, vault string, taskIDs []string) string {
	t.Helper()
	var parts []string
	for _, id := range taskIDs {
		raw, err := readText(filepath.Join(vault, "work", "tasks", id+".md"))
		if err != nil {
			t.Fatal(err)
		}
		data, _, err := parseFrontmatter(raw)
		if err != nil {
			t.Fatal(err)
		}
		parts = append(parts, id+"="+stringField(data, "status")+"/"+stringField(data, "readiness"))
	}
	return strings.Join(parts, ";")
}
