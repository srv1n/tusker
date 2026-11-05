package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestThinDoneConcurrentWriters(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		refuse        bool
	}{
		{"unrelated", "echo log > other-agent.log; mkdir -p .tusker/scratch/peer; echo log > .tusker/scratch/peer/log", false},
		{"owned", "echo changed >> submitted.txt", true},
		{"head", "git -c user.name=Test -c user.email=test@example.com commit -q --allow-empty -m peer", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vault, _, _ := adoptFixture(t, "APP-T-0001", nil)
			dogfoodSetChecks(t, vault, "APP-T-0001", tc.command)
			_, err := thinDoneOne(vault, "APP-T-0001", "agent:test")
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "changed while checks ran") {
					t.Fatalf("want changed-tree refusal, got %v", err)
				}
				if thinStatus(walkthroughNote(t, vault, "APP-T-0001")) == "done" {
					t.Fatal("changed source closed")
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestThinDoneSharesIdenticalChecks(t *testing.T) {
	vault, _, _ := adoptFixture(t, "APP-T-0001", nil)
	writeDirectTaskBody(t, vault, "APP-T-0002", "", map[string]any{"owned_paths": []string{"submitted.txt"}}, "")
	counter := filepath.Join(t.TempDir(), "runs")
	command := "echo x >> " + shellSingleQuote(counter)
	for _, id := range []string{"APP-T-0001", "APP-T-0002"} {
		dogfoodSetChecks(t, vault, id, command)
	}
	if err := thinDone(vault, []string{"APP-T-0001", "APP-T-0002"}, "agent:test"); err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(counter); string(body) != "x\n" {
		t.Fatalf("check repeated: %q", body)
	}
}

func TestThinDoneFinalErrorNamesRefusals(t *testing.T) {
	vault, _, _ := adoptFixture(t, "APP-T-0001", nil)
	dogfoodSetChecks(t, vault, "APP-T-0001", "echo stale-feature >&2; exit 3")
	var err error
	captureStdout(t, func() { err = thinDone(vault, []string{"APP-T-0001", "APP-T-9999"}, "agent:test") })
	if err == nil {
		t.Fatal("failed checks closed")
	}
	for _, text := range []string{"APP-T-0001", "stale-feature", "exit 3", "APP-T-9999", "task not found"} {
		if !strings.Contains(err.Error(), text) {
			t.Fatalf("final error dropped %q: %v", text, err)
		}
	}
}

func TestThinDoneImportsAttributedEvidence(t *testing.T) {
	vault, _, _ := adoptFixture(t, "APP-T-0001", nil)
	repo := v7RepoRoot(vault)
	counter := filepath.Join(t.TempDir(), "runs")
	command := "echo x >> " + shellSingleQuote(counter)
	dogfoodSetChecks(t, vault, "APP-T-0001", command, "test -f submitted.txt")
	head, _ := gitOutputTrim(repo, "rev-parse", "HEAD")
	log := filepath.Join(t.TempDir(), "gate.log")
	if err := os.WriteFile(log, []byte("central gate passed\nEXIT=0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(t.TempDir(), "evidence.json")
	write := func(commit, cmd string, exit any, logPath string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"commit": commit, "checks": []any{map[string]any{"command": cmd, "exit": exit, "log": logPath}}})
		if err := os.WriteFile(receipt, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, commit string
		exit         any
		log          string
	}{
		{"stale", strings.Repeat("0", 40), 0, log},
		{"failed", head, 1, log},
		{"missing exit", head, nil, log},
		{"missing log", head, 0, log + "missing"},
	} {
		write(tc.commit, command, tc.exit, tc.log)
		if _, err := thinLoadCheckEvidence(repo, receipt); err == nil {
			t.Fatalf("accepted %s evidence", tc.name)
		}
	}
	write(head, command, 0, log)
	if err := writeText(filepath.Join(repo, "peer.txt"), "dirty"); err != nil {
		t.Fatal(err)
	}
	if err := doneCmd(Args{"vault": vault, "_pos": "APP-T-0001", "by": "agent:gate-owner", "check-evidence": receipt}); err == nil || !strings.Contains(err.Error(), "clean source checkout") {
		t.Fatalf("dirty evidence import: %v", err)
	}
	if err := os.Remove(filepath.Join(repo, "peer.txt")); err != nil {
		t.Fatal(err)
	}
	if err := doneCmd(Args{"vault": vault, "_pos": "APP-T-0001", "by": "agent:gate-owner", "check-evidence": receipt}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(counter); !os.IsNotExist(err) {
		t.Fatal("imported check was rerun")
	}
	task := walkthroughNote(t, vault, "APP-T-0001")
	if !strings.Contains(task.Body, "attested by agent:gate-owner") || !strings.Contains(task.Body, "sha256:") {
		t.Fatalf("missing attribution: %s", task.Body)
	}
	if thinStatus(task) != "done" {
		t.Fatal("task did not close")
	}
}
