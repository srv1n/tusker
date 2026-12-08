package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyExtractsTheFinalVerdict(t *testing.T) {
	template := `{"type":"user","message":{"content":[{"type":"tool_result","content":"{\"task\":\"<ID>\",\"verdict\":\"accept|rework|escalate\",\"rows\":[]}"}]}}`
	result := `{"type":"result","result":"Row by row it holds up.\n\n{\"task\":\"ABC-T-0001\",\"verdict\":\"rework\",\"rows\":[{\"id\":\"A1\",\"status\":\"PARTIAL\",\"proof_quality\":\"weak\",\"why\":\"x.go:1 {brace}\"}],\"missing\":[\"do it\"],\"confidence\":\"medium\"}\n\nDone."}`
	for name, output := range map[string]string{
		"claude stream": template + "\n" + result + "\n",
		"plain text":    "I read everything.\n{\"task\":\"ABC-T-0001\",\"verdict\":\"rework\",\"rows\":[{\"id\":\"A1\",\"status\":\"PARTIAL\"}],\"missing\":[\"do it\"]}\nthanks",
	} {
		verdict, ok := extractVerifyVerdict([]byte(output))
		if !ok || verdict.Verdict != "rework" || verdict.Task != "ABC-T-0001" || len(verdict.Rows) != 1 || len(verdict.Missing) != 1 {
			t.Fatalf("%s: got %+v ok=%v", name, verdict, ok)
		}
	}
	if _, ok := extractVerifyVerdict([]byte(template + "\nno verdict here\n")); ok {
		t.Fatal("the prompt's template is not a verdict")
	}
}

// TestVerifyOutcomes runs the whole command against a fake verifier: rework
// opens a linked ready task, a chain past two reworks escalates to an owner
// gate, accept marks the task, and --dry-run writes nothing to the repo.
func TestVerifyOutcomes(t *testing.T) {
	t.Setenv("TUSKER_STATE_ROOT", filepath.Join(t.TempDir(), "state"))
	t.Setenv("TUSKER_ACTOR", "owner")
	t.Setenv("ANTHROPIC_API_KEY", "must-not-reach-the-verifier")
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runGitDir(t, repo, "init", "-q")
	runGitDir(t, repo, "config", "user.email", "test@example.com")
	runGitDir(t, repo, "config", "user.name", "Verify Test")
	runGitDir(t, repo, "commit", "-q", "--allow-empty", "-m", "init")
	t.Chdir(repo)
	captureStdout(t, func() {
		if err := initCmd(Args{"yes": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	vault := filepath.Join(repo, ".tusker")

	fake := t.TempDir()
	script := filepath.Join(fake, "verifier")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat > \""+fake+"/stdin\"\necho \"key=${ANTHROPIC_API_KEY:-unset}\" > \""+fake+"/env\"\ncat \""+fake+"/out\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(config, []byte("verify:\n  command: [\""+script+"\", --model, fake]\n  jobs: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUSKER_CONFIG", config)
	answer := func(id, verdict string) {
		out := `{"type":"result","result":"Checked.\n{\"task\":\"` + id + `\",\"verdict\":\"` + verdict + `\",\"rows\":[{\"id\":\"A1\",\"status\":\"PARTIAL\",\"proof_quality\":\"hollow\",\"why\":\"src/f.txt:1 only says new\"}],\"missing\":[\"Make src/f.txt say newer\",\"Test | the pipe\"],\"question\":\"Should src be newer or newest?\",\"rulings_checked\":[\"src-floor-ruling\"],\"confidence\":\"high\"}"}`
		if err := os.WriteFile(filepath.Join(fake, "out"), []byte(out+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	verify := func(args Args) string {
		args["vault"] = vault
		var err error
		out := captureStdout(t, func() { err = verifyCmd(args) })
		if err != nil {
			t.Fatalf("verify %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(out)
	}
	done := func(id string) {
		captureStdout(t, func() {
			if err := doneCmd(Args{"vault": vault, "_pos": id, "by": "agent:a"}); err != nil {
				t.Fatal(err)
			}
		})
	}

	if err := writeText(filepath.Join(repo, "src", "f.txt"), "new\n"); err != nil {
		t.Fatal(err)
	}
	bodyFile := filepath.Join(t.TempDir(), "body.md")
	if err := writeText(bodyFile, "## Intent\nUpdate src.\n\n## Acceptance\n| ID | Outcome | Proof |\n| --- | --- | --- |\n| A1 | src is new | Verification A1 |\n\n## Verification\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: grep -q new src/f.txt | pending | - |\n"); err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() {
		if err := newCmd(Args{"vault": vault, "_pos0": "task", "title": "Src", "work-level": "light", "body-file": bodyFile, "epic": "VRF", "owned-paths": "src", "by": "agent:a"}); err != nil {
			t.Fatal(err)
		}
	})
	ruling := "---\nkind: decision\nsubject: src-floor-ruling\ndomain: indexing\ntopics: [quality]\nstatus: accepted\nread_when: \"Changing src\"\nskip_when: \"Never\"\ncreated: 2026-12-01\ndecided_by: \"Owner\"\n---\n\n# Src floor\n\n## Context\nbackground noise\n\n## Rules\nSrc stays new until the owner rules otherwise.\n"
	if err := writeText(filepath.Join(repo, "docs", "system", "indexing", "src-floor-ruling.md"), ruling); err != nil {
		t.Fatal(err)
	}
	otherBody := filepath.Join(t.TempDir(), "other.md")
	if err := writeText(otherBody, "## Intent\nFollow up on VRF-T-0001.\n\n## Acceptance\n| ID | Outcome | Proof |\n| --- | --- | --- |\n| A1 | later | Verification A1 |\n\n## Verification\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: true | pending | - |\n"); err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() {
		if err := newCmd(Args{"vault": vault, "_pos0": "task", "title": "Later src work", "work-level": "light", "body-file": otherBody, "epic": "OTH", "by": "agent:a"}); err != nil {
			t.Fatal(err)
		}
	})
	runGitDir(t, repo, "add", "-A")
	runGitDir(t, repo, "commit", "-q", "-m", "Update src (VRF-T-0001)")
	done("VRF-T-0001")

	answer("VRF-T-0001", "rework")
	if got := verify(Args{"_pos": "VRF-T-0001"}); got != "VRF-T-0001 rework → VRF-T-0002 (2 missing)" {
		t.Fatalf("rework line: %q", got)
	}
	stdin, _ := os.ReadFile(filepath.Join(fake, "stdin"))
	env, _ := os.ReadFile(filepath.Join(fake, "env"))
	if !strings.Contains(string(stdin), "You are the verifier") || !strings.Contains(string(stdin), "Update src (VRF-T-0001)") || !strings.Contains(string(stdin), "closed_commit: ") {
		t.Fatalf("verifier input lacks prompt, commits or closed_commit:\n%s", stdin)
	}
	if !strings.Contains(string(stdin), "### src-floor-ruling (decision, accepted)") || !strings.Contains(string(stdin), "Src stays new until") || strings.Contains(string(stdin), "background noise") {
		t.Fatalf("verifier input lacks the ruling's rules section:\n%s", stdin)
	}
	if !strings.Contains(string(stdin), "## Open tasks that may already track a gap") || !strings.Contains(string(stdin), "- OTH-T-0001 (backlog) Later src work") {
		t.Fatalf("verifier input lacks the open task naming it:\n%s", stdin)
	}
	if strings.TrimSpace(string(env)) != "key=unset" {
		t.Fatalf("API key reached the verifier: %s", env)
	}
	original := walkthroughNote(t, vault, "VRF-T-0001")
	if stringField(original.Data, "status") != "done" || stringField(original.Data, "verify_verdict") != "rework" || stringField(original.Data, "verify_followup") != "VRF-T-0002" {
		t.Fatalf("original after rework: %v", original.Data)
	}
	if !strings.Contains(original.Body, "## Verifier") || !strings.Contains(original.Body, "- A1 PARTIAL, hollow proof: src/f.txt:1 only says new") || !strings.Contains(original.Body, "Transcript: .tusker/verify/VRF-T-0001/") {
		t.Fatalf("verifier section:\n%s", original.Body)
	}
	rework := walkthroughNote(t, vault, "VRF-T-0002")
	if stringField(rework.Data, "rework_of") != "VRF-T-0001" || stringField(rework.Data, "status") != "ready" || stringField(rework.Data, "epic") != "VRF" {
		t.Fatalf("rework task: %v", rework.Data)
	}
	if got := v7AcceptanceIDs(rework.Body); strings.Join(got, ",") != "A1,A2" || !strings.Contains(rework.Body, `Test \| the pipe`) || !strings.Contains(rework.Body, "| A1, A2 | command: grep -q new src/f.txt | pending |") {
		t.Fatalf("rework body (%v):\n%s", got, rework.Body)
	}
	if !strings.Contains(rework.Body, "## Verifier findings on VRF-T-0001\n- A1 partial, hollow proof: src/f.txt:1 only says new") {
		t.Fatalf("rework body lacks the verifier findings:\n%s", rework.Body)
	}
	if transcripts, _ := filepath.Glob(filepath.Join(vault, "verify", "VRF-T-0001", "*.jsonl")); len(transcripts) != 1 {
		t.Fatalf("transcripts: %v", transcripts)
	}

	// Two more reworks deep, the next rework verdict escalates instead.
	done("VRF-T-0002")
	answer("VRF-T-0002", "rework")
	if got := verify(Args{"_pos": "VRF-T-0002"}); got != "VRF-T-0002 rework → VRF-T-0003 (2 missing)" {
		t.Fatalf("second rework: %q", got)
	}
	done("VRF-T-0003")
	answer("VRF-T-0003", "rework")
	if got := verify(Args{"_pos": "VRF-T-0003"}); !strings.HasPrefix(got, "VRF-T-0003 escalate → VRF-G-0001 (rework chain of VRF-T-0001 is 2 deep): Should src be newer") {
		t.Fatalf("capped rework: %q", got)
	}
	gate, _, err := parseFrontmatterMustRead(filepath.Join(vault, "work", "gates", "VRF-G-0001.md"))
	if err != nil || stringField(gate, "owner") != "human:owner" || stringField(gate, "status") != "open" || boolField(gate, "blocking") {
		t.Fatalf("gate: %v %v", gate, err)
	}
	if why := stringField(gate, "why_agent_cannot"); !strings.Contains(why, "Rulings checked: src-floor-ruling") {
		t.Fatalf("escalation does not name the rulings it checked: %q", why)
	}
	if escalated := walkthroughNote(t, vault, "VRF-T-0003"); !strings.Contains(escalated.Body, "Rulings checked: src-floor-ruling") {
		t.Fatalf("verifier section lacks rulings checked:\n%s", escalated.Body)
	}
	if !strings.Contains(v7HumanActionsDashboard(mustLoadV7Index(t, vault)), "VRF-G-0001") {
		t.Fatal("escalation gate missing from the human-actions dashboard")
	}

	// --dry-run touches nothing in the repo.
	before, _ := os.ReadFile(original.AbsolutePath)
	answer("VRF-T-0001", "accept")
	if got := verify(Args{"_pos": "VRF-T-0001", "dry-run": "true"}); !strings.HasPrefix(got, "VRF-T-0001 accept (dry run)\n--- VRF-T-0001 gets\n## Verifier") {
		t.Fatalf("dry run: %q", got)
	}
	if after, _ := os.ReadFile(original.AbsolutePath); string(after) != string(before) {
		t.Fatal("dry run changed the task")
	}
	if transcripts, _ := filepath.Glob(filepath.Join(vault, "verify", "VRF-T-0001", "*.jsonl")); len(transcripts) != 1 {
		t.Fatalf("dry run wrote a transcript in the repo: %v", transcripts)
	}

	// accept replaces the earlier verdict; nothing is left pending.
	if got := verify(Args{"_pos": "VRF-T-0001"}); got != "VRF-T-0001 accept" {
		t.Fatalf("accept: %q", got)
	}
	original = walkthroughNote(t, vault, "VRF-T-0001")
	if stringField(original.Data, "verify_verdict") != "accept" || stringField(original.Data, "verify_followup") != "" || strings.Count(original.Body, "## Verifier") != 1 {
		t.Fatalf("accept record: %v\n%s", original.Data, original.Body)
	}
	if got := verify(Args{"pending": "true"}); got != "nothing to verify" {
		t.Fatalf("pending: %q", got)
	}
}

func mustLoadV7Index(t *testing.T, vault string) v7Index {
	t.Helper()
	idx, err := loadV7Index(vault)
	if err != nil {
		t.Fatal(err)
	}
	return idx
}
