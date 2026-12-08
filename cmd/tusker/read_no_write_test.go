package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestReadCommandsLeaveOlderVaultUntouched pins the rule that read commands
// never upgrade or regenerate a vault: an older vault (task front matter
// without the derived readiness/next_* projection, a stale state_rev, no
// _generated indexes or dashboards) stays byte-for-byte and mtime-for-mtime
// identical across list, show, now and docs find. Only an explicit repair
// (`tusker check --fix`: reconcile + reindex) may rewrite it.
func TestReadCommandsLeaveOlderVaultUntouched(t *testing.T) {
	stateRoot := t.TempDir()
	if err := os.Chmod(stateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUSKER_STATE_ROOT", stateRoot)
	repoRoot, vault := olderSchemaReadFixture(t)
	before := snapshotReadNoWriteTree(t, repoRoot)

	for _, argv := range [][]string{
		{"list"},
		{"list", "tasks"},
		{"list", "--all"},
		{"list", "--json"},
		{"list", "gates"},
		{"show", "APP-T-0001"},
		{"show", "APP-T-0002", "--capsule"},
		{"show", "APP-T-0001", "--json"},
		{"show", "APP"},
		{"now"},
		{"now", "APP"},
		{"now", "--all", "--json"},
		{"docs", "find", "overview"},
	} {
		command, args := parseCLI(append(append([]string{"tusker"}, argv...), "--vault", vault))
		captureStdout(t, func() {
			if code, err := run(command, args); err != nil || code != 0 {
				t.Fatalf("tusker %s: code=%d err=%v", strings.Join(argv, " "), code, err)
			}
		})
		assertReadNoWriteTreeEqual(t, before, snapshotReadNoWriteTree(t, repoRoot), "tusker "+strings.Join(argv, " "))
	}

	// Control: the fixture really is out of date, so the explicit repair path
	// still upgrades it. Without this the test above could pass vacuously.
	captureStdout(t, func() {
		if err := reconcileV7Cmd(Args{"vault": vault, "force": "true", "quiet": "true"}); err != nil {
			t.Fatalf("explicit reconcile: %v", err)
		}
		if err := reindex(Args{"vault": vault, "quiet": "true"}); err != nil {
			t.Fatalf("explicit reindex: %v", err)
		}
	})
	after := snapshotReadNoWriteTree(t, repoRoot)
	for _, rel := range []string{".tusker/work/tasks/APP-T-0001.md", ".tusker/_generated/indexes/tasks.json"} {
		if before[rel] == after[rel] {
			t.Fatalf("explicit repair left %s unchanged; the fixture is not an older vault", rel)
		}
	}
}

// olderSchemaReadFixture builds a current vault, then strips it back to the
// shape an older Tusker left behind.
func olderSchemaReadFixture(t *testing.T) (string, string) {
	t.Helper()
	repoRoot := t.TempDir()
	vault := filepath.Join(repoRoot, ".tusker")
	if err := bootstrap(Args{"vault": vault, "quiet": "true"}); err != nil {
		t.Fatal(err)
	}
	if err := newV7Epic(Args{"vault": vault, "quiet": "true", "acronym": "APP", "title": "App", "summary": "Read commands stay read-only.", "v7": "true"}); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"First task", "Second task"} {
		if err := newV7Task(Args{"owned-paths": "cmd/tusker", "vault": vault, "quiet": "true", "epic": "APP", "title": title, "risk": "low", "priority": "p1", "v7": "true"}); err != nil {
			t.Fatal(err)
		}
	}
	captureStdout(t, func() {
		if err := reindex(Args{"vault": vault, "quiet": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	writeDocsFixture(t, repoRoot, "docs/system/overview.md", "---\nsubject: overview\nstatus: canonical\nread_when: starting here\n---\n# Overview\n\nThe overview of the app.\n")

	// Older task front matter: no derived readiness/next_* projection, and a
	// body edited after its state_rev was stamped.
	for i, id := range []string{"APP-T-0001", "APP-T-0002"} {
		path := filepath.Join(vault, "work", "tasks", id+".md")
		data, body, err := parseFrontmatterMustRead(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"readiness", "next_owner", "next_source", "next_ref", "next_action"} {
			delete(data, key)
		}
		if i == 0 {
			body += "\n## Older note\n\nEdited by an older Tusker after the state_rev was stamped.\n"
		}
		raw, err := serializeDocument(data, body, v7FrontmatterOrder["task"])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Older vaults predate some generated projections; reads must not create them.
	for _, rel := range []string{"_generated/indexes/tasks.json", "_generated/indexes/summary.json", "dashboards"} {
		if err := os.RemoveAll(filepath.Join(vault, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	// Pin every mtime in the past so any rewrite, even of identical bytes, shows.
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	err := filepath.WalkDir(repoRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, old, old)
	})
	if err != nil {
		t.Fatal(err)
	}
	return repoRoot, vault
}

// snapshotReadNoWriteTree records every file and directory under root with
// its mode, mtime and (for files) bytes.
func snapshotReadNoWriteTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		stamp := info.Mode().String() + " " + info.ModTime().UTC().Format(time.RFC3339Nano)
		if entry.IsDir() {
			out[filepath.ToSlash(rel)+"/"] = stamp
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = stamp + "\n" + string(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertReadNoWriteTreeEqual(t *testing.T, want, got map[string]string, label string) {
	t.Helper()
	var diffs []string
	for path, before := range want {
		after, ok := got[path]
		switch {
		case !ok:
			diffs = append(diffs, "removed "+path)
		case after != before:
			diffs = append(diffs, "changed "+path)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			diffs = append(diffs, "added "+path)
		}
	}
	if len(diffs) > 0 {
		sort.Strings(diffs)
		t.Fatalf("%s wrote to the vault:\n  %s", label, strings.Join(diffs, "\n  "))
	}
}
