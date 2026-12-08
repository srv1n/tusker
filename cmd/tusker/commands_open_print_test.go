package main

import (
	"path/filepath"
	"testing"
)

func TestPrintRendersPlainMarkdownSlices(t *testing.T) {
	vault := filepath.Join(t.TempDir(), "vault")
	if err := bootstrapV7Profile(vault, "v7"); err != nil {
		t.Fatal(err)
	}
	mustRunIndexTest(t, Args{"vault": vault, "quiet": "true", "acronym": "APP", "title": "App V7", "summary": "Build the app foundation.", "v7": "true"}, newV7Epic)
	mustRunIndexTest(t, Args{"vault": vault, "quiet": "true", "epic": "APP", "title": "Markdown task", "risk": "low", "priority": "p2", "owned-paths": "src", "v7": "true"}, newV7Task)

	full := captureStdout(t, func() {
		if err := printCmd(Args{"vault": vault, "id": "APP-T-0001", "plain": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	assertContainsIndexTest(t, full, "# APP-T-0001")
	assertContainsIndexTest(t, full, "Markdown task")

	acceptance := captureStdout(t, func() {
		if err := printCmd(Args{"vault": vault, "id": "APP-T-0001", "acceptance": "true", "plain": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	assertContainsIndexTest(t, acceptance, "# APP-T-0001  ")
	assertContainsIndexTest(t, acceptance, "## Acceptance")

	capsule := captureStdout(t, func() {
		if err := printCmd(Args{"vault": vault, "id": "APP-T-0001", "capsule": "true", "plain": "true"}); err != nil {
			t.Fatal(err)
		}
	})
	if capsule != acceptance {
		t.Fatalf("--capsule and --acceptance must print the same ticket:\n%s\n---\n%s", capsule, acceptance)
	}
}

func TestRenderTerminalMarkdownHonorsWidth(t *testing.T) {
	markdown := "# Long Markdown Heading For Width Detection\n\n- This bullet has enough text to prove Glamour receives the same terminal width as list tables.\n"

	rendered, err := renderTerminalMarkdown(markdown, Args{"width": "56", "style": "dark"})
	if err != nil {
		t.Fatal(err)
	}
	assertMaxLineWidthIndexTest(t, rendered, 56)
}

func TestTerminalOutputWidthHonorsExplicitOverride(t *testing.T) {
	t.Setenv("COLUMNS", "120")
	t.Setenv("TUSKER_WIDTH", "90")

	assertEqual(t, 52, terminalOutputWidth(Args{"width": "52"}), "explicit terminal width")
	assertEqual(t, 90, terminalOutputWidth(Args{}), "TUSKER_WIDTH fallback")
	assertEqual(t, 40, terminalWidthArg("12"), "minimum terminal width clamp")
}
