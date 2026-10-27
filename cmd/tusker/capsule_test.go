package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCapsuleTemplatesCreateScaffolds(t *testing.T) {
	vault := filepath.Join(t.TempDir(), "vault")
	if err := bootstrapV7Profile(vault, "v7"); err != nil {
		t.Fatal(err)
	}
	if err := newV7Epic(Args{"vault": vault, "quiet": "true", "acronym": "APP", "title": "App", "summary": "App work.", "v7": "true"}); err != nil {
		t.Fatal(err)
	}
	if err := newV7Domain(Args{"vault": vault, "quiet": "true", "v7": "true", "id": "providers", "title": "Providers", "summary": "Provider integrations."}); err != nil {
		t.Fatal(err)
	}
	writeKnowledgeRunbookForTest(t, vault, "providers", "oauth-refresh", "OAuth refresh", "OAuth refresh.")
	for _, rel := range []string{
		"work/epics/APP.md",
		"knowledge/domains/providers/INDEX.md",
		"knowledge/domains/providers/CANON.md",
		"knowledge/domains/providers/runbooks/oauth-refresh.md",
		"SKILL.md",
	} {
		data, _, err := parseFrontmatterMustRead(filepath.Join(vault, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		capsule := frontmatterCapsuleFor(Note{Data: data})
		if !capsule.Present {
			t.Fatalf("%s missing capsule scaffold", rel)
		}
		if rel != "SKILL.md" && !capsuleHasContent(capsule) {
			t.Fatalf("%s capsule should provide useful routing, got %#v", rel, capsule)
		}
	}
}

func TestCapsuleSpecValidationScansCanonicalSpecs(t *testing.T) {
	repo := t.TempDir()
	vault := filepath.Join(repo, ".tusker")
	if err := ensureDir(filepath.Join(repo, ".tusker", "specs")); err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(repo, ".tusker", "specs", "missing.md"), "# Missing capsule\n"); err != nil {
		t.Fatal(err)
	}
	errs, warns := validateSpecCapsules(vault)
	if len(errs) != 0 || !issuesContainCode(warns, "CAPSULE_MISSING") {
		t.Fatalf("expected missing spec capsule warning, errs=%#v warns=%#v", errs, warns)
	}
}

func TestCapsuleValidationLeavesForeignV7SchemaOnLegacyPath(t *testing.T) {
	vault := filepath.Join(t.TempDir(), "repo", ".tusker")
	if err := ensureDir(vault); err != nil {
		t.Fatal(err)
	}
	if err := writeText(managedTuskerConfigPath(vault), "validation:\n  capsule_token_budget: 5\n"); err != nil {
		t.Fatal(err)
	}
	note := Note{Data: map[string]any{
		"schema":  "foo.bar/v7",
		"kind":    "doc",
		"capsule": capsuleBlock("one two three four five six", nil, nil),
	}}
	var errs, warns []Issue
	validateCapsule(note, vault, "docs/spec.md", true, &errs, &warns)
	if len(errs) != 0 || !issuesContainCode(warns, "CAPSULE_LONG") || issuesContainCode(warns, "CAPSULE_TOKEN_BUDGET_WARN") {
		t.Fatalf("foreign V7 schema should use legacy capsule validation, errs=%#v warns=%#v", errs, warns)
	}
}

func TestCapsuleValidationWarnsAndFailsByBudget(t *testing.T) {
	vault := filepath.Join(t.TempDir(), "repo", ".tusker")
	if err := ensureDir(vault); err != nil {
		t.Fatal(err)
	}
	if err := writeText(managedTuskerConfigPath(vault), "validation:\n  capsule_token_budget: 5\n"); err != nil {
		t.Fatal(err)
	}
	note := Note{Data: map[string]any{
		"schema":  "tusker.domain/v7",
		"kind":    "domain",
		"id":      "project",
		"capsule": capsuleBlock("one two three four five six", nil, nil),
	}}
	var errs, warns []Issue
	validateCapsule(note, vault, "knowledge/domains/project/INDEX.md", true, &errs, &warns)
	if len(errs) != 0 || !issuesContainCode(warns, "CAPSULE_TOKEN_BUDGET_WARN") {
		t.Fatalf("expected budget warning only, errs=%#v warns=%#v", errs, warns)
	}
	note.Data["capsule"] = capsuleBlock("one two three four five six seven eight nine ten eleven", nil, nil)
	errs, warns = nil, nil
	validateCapsule(note, vault, "knowledge/domains/project/INDEX.md", true, &errs, &warns)
	if !issuesContainCode(errs, "CAPSULE_TOKEN_BUDGET_EXCEEDED") {
		t.Fatalf("expected hard budget error, errs=%#v warns=%#v", errs, warns)
	}
	delete(note.Data, "capsule")
	errs, warns = nil, nil
	validateCapsule(note, vault, "knowledge/domains/project/INDEX.md", true, &errs, &warns)
	if !issuesContainCode(warns, "CAPSULE_MISSING") {
		t.Fatalf("expected missing capsule warning, errs=%#v warns=%#v", errs, warns)
	}
}

func capsuleBlock(what string, useWhen, skipWhen []string) map[string]any {
	return map[string]any{
		"what":      strings.TrimSpace(what),
		"use_when":  filterStrings(useWhen),
		"skip_when": filterStrings(skipWhen),
	}
}
