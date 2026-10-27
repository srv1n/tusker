package main

import (
	"path/filepath"
	"testing"
)

func acceptTestVaultWithTask(t *testing.T) (string, string) {
	t.Helper()
	vault := filepath.Join(t.TempDir(), ".tusker")
	if err := bootstrap(Args{"vault": vault, "quiet": "true"}); err != nil {
		t.Fatal(err)
	}
	if err := newV7Epic(Args{"vault": vault, "quiet": "true", "acronym": "APP", "title": "Accept", "summary": "One-step accept.", "v7": "true"}); err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(v7RepoRoot(vault), "test_accept.py"), "import unittest\nclass Proof(unittest.TestCase):\n    def test_accept(self):\n        self.assertTrue(True)\n"); err != nil {
		t.Fatal(err)
	}
	if err := newV7Task(Args{"owned-paths": "cmd/tusker", "vault": vault, "quiet": "true", "epic": "APP", "title": "Finished work", "risk": "low", "priority": "p1", "proof-mode": "inline", "proof-required": "focused_test", "v7": "true"}); err != nil {
		t.Fatal(err)
	}
	return vault, "APP-T-0001"
}

func acceptTestTaskData(t *testing.T, vault, id string) map[string]any {
	t.Helper()
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	task, ok := idx.Tasks[id]
	if !ok {
		t.Fatalf("task %s not found after accept", id)
	}
	return task.Data
}
