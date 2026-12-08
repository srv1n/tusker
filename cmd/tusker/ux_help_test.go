package main

import (
	"io"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestMissingVaultGuidancePreservesStructuredContext(t *testing.T) {
	previousWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tempDir := t.TempDir()
	if err := os.Chdir(tempDir); err != nil {
		t.Fatal(err)
	}
	expectedWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previousWD); err != nil {
			t.Fatalf("restore working directory: %v", err)
		}
	})

	_, err = resolveVaultPath(Args{}, false)
	if err == nil {
		t.Fatal("expected missing vault error")
	}
	issue := errorToIssue(err)
	if !strings.Contains(issue.Message, "No Tusker vault found.") {
		t.Fatalf("unexpected message: %s", issue.Message)
	}
	for _, expected := range []string{
		"tusker init --yes",
		"tusker --vault <path>",
	} {
		if !strings.Contains(issue.Message, expected) {
			t.Fatalf("message missing %q: %s", expected, issue.Message)
		}
	}
	context, ok := issue.Context.(map[string]any)
	if !ok {
		t.Fatalf("expected structured context, got %T", issue.Context)
	}
	assertEqual(t, "--vault", context["arg"], "missing vault context arg")
	assertEqual(t, expectedWD, context["cwd"], "missing vault context cwd")
	assertEqual(t, "tusker init --yes", context["repo_wiring"], "missing vault repo-wiring guidance")
	assertEqual(t, "--vault <path>", context["existing_vault"], "missing vault existing-vault guidance")
}

func TestWaveCreateHelpShowsAuthoringSchema(t *testing.T) {
	output := captureStdout(t, func() { printCommandHelpFull("new") })
	for _, expected := range []string{"tusker.wave-authoring/v1", "human_actions:", "owned_paths:", "kind:", "command:", "ledger:"} {
		if !strings.Contains(output, expected) {
			t.Fatalf("new help missing %q:\n%s", expected, output)
		}
	}
}

func TestParseCLIHandlesNoCommand(t *testing.T) {
	for _, argv := range [][]string{
		nil,
		{"tusker"},
	} {
		command, args := parseCLI(argv)
		assertEqual(t, "", command, "parsed command")
		assertEqual(t, 0, len(args), "parsed args")
	}
}

// stdoutCaptureMu serializes captures: os.Stdout is process-wide, so two
// overlapping captures in parallel tests would swap each other's pipes.
var stdoutCaptureMu sync.Mutex

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	stdoutCaptureMu.Lock()
	defer stdoutCaptureMu.Unlock()
	previous := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	type readResult struct {
		output []byte
		err    error
	}
	done := make(chan readResult, 1)
	go func() {
		output, err := io.ReadAll(reader)
		done <- readResult{output: output, err: err}
	}()
	os.Stdout = writer
	defer func() {
		os.Stdout = previous
	}()

	fn()

	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	return string(result.output)
}

func TestParseCLIJoinsOnlyTableSubcommands(t *testing.T) {
	cases := []struct {
		argv    []string
		command string
		pos0    string
	}{
		{[]string{"tusker", "daemon", "run"}, "daemon run", ""},
		{[]string{"tusker", "daemon", "status"}, "daemon", "status"},
		{[]string{"tusker", "runs", "say", "ORC-T-0018"}, "runs say", "ORC-T-0018"},
		{[]string{"tusker", "start", "ORC-T-0018", "--by", "agent:codex"}, "start", "ORC-T-0018"},
		{[]string{"tusker", "config", "automation.profiles", "--json"}, "config", "automation.profiles"},
		{[]string{"tusker", "new", "epic"}, "new", "epic"},
		{[]string{"tusker", "gate", "satisfy", "G-0001"}, "gate", "satisfy"},
		{[]string{"tusker", "hook", "install"}, "hook", "install"},
		{[]string{"tusker", "help", "runs", "events"}, "help", "runs"},
	}
	for _, tc := range cases {
		command, args := parseCLI(tc.argv)
		assertEqual(t, tc.command, command, "parsed command")
		assertEqual(t, tc.pos0, args.String("_pos0"), "first positional")
	}
}

// Every command must answer --help from the table without opening a vault,
// and carry the use/avoid guidance agents grep for.
func TestEveryCommandHasInertGuidedHelp(t *testing.T) {
	groups := map[string]bool{}
	for _, g := range cliGroups {
		groups[g.Name] = true
	}
	for _, c := range cliCommands {
		if !groups[c.Group] {
			t.Errorf("%s: unknown group %q", c.Name, c.Group)
		}
		if c.Summary == "" || !strings.HasPrefix(c.Use, "Use ") || c.Avoid == "" {
			t.Errorf("%s: missing summary or use/avoid guidance: %#v", c.Name, c)
		}
		output := captureStdout(t, func() {
			if code, err := runInner(c.Name, Args{"help": "true"}); code != 0 || err != nil {
				t.Errorf("%s --help: code=%d err=%v", c.Name, code, err)
			}
		})
		if !strings.Contains(output, "tusker "+c.Name+" — ") {
			t.Errorf("%s --help is not command-specific:\n%s", c.Name, output)
		}
	}
}

// The index is short and verb-first; every command it names must exist, and
// help --all lists every visible command.
func TestHelpIndexNamesRealCommandsAndAllListsEveryVisibleOne(t *testing.T) {
	index := captureStdout(t, func() { printHelp(false) })
	if lines := strings.Count(index, "\n"); lines > 30 {
		t.Errorf("help index is %d lines; keep it near 25", lines)
	}
	if strings.Contains(index, "help | grep") {
		t.Error("the index must be short enough to read, not a grep recipe")
	}
	for _, line := range strings.Split(index, "\n") {
		fields := strings.Fields(line)
		for i, f := range fields {
			if f != "tusker" || i+1 >= len(fields) {
				continue
			}
			word := strings.Trim(fields[i+1], "<>[]|")
			if word == "<command>" || word == "command" || word == "help" {
				continue
			}
			if lookupCommand(word) == nil && lookupCommand(word+" "+strings.Trim(fieldAt(fields, i+2), "<>[]|")) == nil && len(commandChildren(word)) == 0 {
				t.Errorf("index names unknown command %q in %q", word, line)
			}
		}
	}
	all := captureStdout(t, func() { printHelp(true) })
	for _, c := range cliCommands {
		if has := strings.Contains(all, "tusker "+c.Name+" "); !has {
			t.Errorf("%s missing from help --all", c.Name)
		}
	}
	if printCommandHelp("hook") {
		t.Fatal("removed hook command is still advertised")
	}
}

func fieldAt(fields []string, i int) string {
	if i < len(fields) {
		return fields[i]
	}
	return ""
}

// Command help is scoped to the command: usage, allowed values, one example,
// within about 300 tokens. new gate lists the gate kinds; every group named in
// the index answers help <group>.
func TestCommandHelpIsScopedAndShort(t *testing.T) {
	for _, c := range cliCommands {
		if c.Hidden {
			continue
		}
		out := captureStdout(t, func() { printCommandHelp(c.Name) })
		if len(out) > 1400 {
			t.Errorf("%s --help is %d bytes; keep it near 300 tokens", c.Name, len(out))
		}
	}
	gate := captureStdout(t, func() { printCommandHelp("new gate") })
	for _, want := range []string{"destructive_external_action", "subjective_acceptance", "--why-agent-cannot", "example:"} {
		if !strings.Contains(gate, want) {
			t.Errorf("new gate --help missing %q:\n%s", want, gate)
		}
	}
	if strings.Contains(gate, "tusker new epic") || strings.Contains(gate, "tusker edit") {
		t.Errorf("new gate --help leaks other kinds:\n%s", gate)
	}
	for _, g := range cliGroups {
		if g.Name == "internal" {
			continue
		}
		out := captureStdout(t, func() {
			if code, err := runInner("help", Args{"_pos": g.Name, "_pos0": g.Name}); code != 0 || err != nil {
				t.Errorf("help %s: code=%d err=%v", g.Name, code, err)
			}
		})
		if lookupCommand(g.Name) != nil {
			if !strings.HasPrefix(out, "tusker "+g.Name+" — ") {
				t.Errorf("help %s did not print the command:\n%s", g.Name, out)
			}
			continue
		}
		if !strings.HasPrefix(out, g.Name+": ") {
			t.Errorf("help %s did not list the group:\n%s", g.Name, out)
		}
	}
	work := captureStdout(t, func() { printHelpFor("work", true) })
	if strings.Contains(work, "work submit") || strings.Contains(work, "work reconcile") {
		t.Errorf("stale work submit/reconcile text:\n%s", work)
	}
}

func TestUnknownAndRemovedCommandsPointToReplacements(t *testing.T) {
	if _, err := runInner("claim", Args{"json": "true"}); err == nil || !strings.Contains(errorToIssue(err).Hint, "tusker start") {
		t.Fatalf("removed claim did not name its replacement: %v", err)
	}
	if got := suggestCommands("runs stp"); len(got) == 0 || got[0] != "runs stop" {
		t.Fatalf("suggestions for a typo = %v", got)
	}
	if got := suggestCommands("gate"); len(got) == 0 || got[0] != "new gate" {
		t.Fatalf("a noun maps to its command: %v", got)
	}
	for _, got := range suggestCommands("docs find") {
		if got == "docs verify" {
			t.Fatalf("docs find must never suggest docs verify: %v", suggestCommands("docs find"))
		}
	}
	if code, _ := runInner("runs bogus", Args{}); code == 0 {
		t.Fatal("unknown subcommand of a family succeeded")
	}
}

func TestErrorsCarryTheFix(t *testing.T) {
	err := invalidEnum(errorInvalidField, "gate kind", "zzz", v7GateKinds)
	if msg := err.Error(); !strings.Contains(msg, "invalid gate kind: zzz (valid: auth, billing, ci, ") || !strings.Contains(msg, "subjective_acceptance") {
		t.Fatalf("enum error must list the valid values: %v", err)
	}
	ids := []string{"AOS-T-0010", "AOS-T-0012", "AOS-T-0040", "BFL-T-0011"}
	if got := nearestIDs("AOS-T-0011", ids); len(got) != 2 || got[0] != "AOS-T-0010" || got[1] != "AOS-T-0012" {
		t.Fatalf("nearest IDs = %v", got)
	}
	if got := nearestIDs("aos-t-0010x", ids); len(got) == 0 || got[0] != "AOS-T-0010" {
		t.Fatalf("a slip finds its ID: %v", got)
	}
	_, err = resolveNoteFromNotes([]Note{{Data: map[string]any{"id": "AOS-T-0010"}}, {Data: map[string]any{"id": "AOS-T-0012"}}}, "AOS-T-0011")
	if err == nil || !strings.Contains(err.Error(), "(nearest: AOS-T-0010, AOS-T-0012)") {
		t.Fatalf("NOT_FOUND must suggest the nearest IDs: %v", err)
	}
}
