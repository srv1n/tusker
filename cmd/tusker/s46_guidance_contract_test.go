package main

import (
	"path/filepath"
	"strings"
	"testing"

	"tusker/internal/docgraph"
)

func assertS46Contains(t *testing.T, rel, body string, wants ...string) {
	t.Helper()
	flat := strings.Join(strings.Fields(body), " ")
	for _, want := range wants {
		if !strings.Contains(flat, want) {
			t.Fatalf("%s lacks %q", rel, want)
		}
	}
}

// TestS46DocScaffoldsCarryKindLifecycle: scaffolds carry kind-specific
// lifecycle, and a fresh portable scaffold validates and resolves subjects.
func TestS46DocScaffoldsCarryKindLifecycle(t *testing.T) {
	// Implemented scaffold boundaries: kind-specific lifecycle separate from
	// code conformance, proposals carry updates, decisions carry decides_for.
	docScaffold := docsScaffoldPortable("scaffold-doc", docgraph.KindDoc, "overview", "", "Reading this test document.", "Reading anything else.")
	assertS46Contains(t, "doc scaffold", docScaffold, "kind: doc", "status: current", "code_conformance: not_applicable")
	proposalScaffold := docsScaffoldPortable("scaffold-cap", docgraph.KindProposal, "overview", "", "Reading this test document.", "Reading anything else.")
	assertS46Contains(t, "proposal scaffold", proposalScaffold, "kind: proposal", "status: proposed", "updates: []")
	decisionScaffold := docsScaffoldPortable("scaffold-model", docgraph.KindDecision, "overview", "scaffold-cap", "Reading this test document.", "Reading anything else.")
	assertS46Contains(t, "decision scaffold", decisionScaffold, "kind: decision", "decides_for: scaffold-cap")
	for _, scaffold := range []string{proposalScaffold, decisionScaffold} {
		assertS46Contains(t, "scaffold", scaffold, "code_conformance: unverified")
	}

	// A fresh scaffold answers the four cold-reader questions with exact
	// actionable destinations and passes repository validation.
	fresh := t.TempDir()
	writeDocsFixture(t, fresh, "docs/system/00-overview.md",
		"---\nread_when: \"Reading fixture.\"\nskip_when: \"Reading elsewhere.\"\nsubject: overview\nkind: doc\nstatus: current\ncode_conformance: not_applicable\n---\n\n# Overview\n")
	writeDocsFixture(t, fresh, "docs/system/domains/billing/00-index.md",
		"---\nread_when: \"Reading fixture.\"\nskip_when: \"Reading elsewhere.\"\nsubject: billing\nkind: doc\nstatus: current\ncode_conformance: not_applicable\npart_of: overview\n---\n\n# Billing\n")
	writeDocsFixture(t, fresh, "docs/system/domains/billing/billing-overview.md",
		"---\nread_when: \"Reading fixture.\"\nskip_when: \"Reading elsewhere.\"\nsubject: billing-overview\nkind: doc\nstatus: current\ncode_conformance: not_applicable\npart_of: billing\n---\n\n# Billing overview\n")
	writeDocsFixture(t, fresh, "docs/system/proposals/billing-cap.md",
		"---\nread_when: \"Reading fixture.\"\nskip_when: \"Reading elsewhere.\"\nsubject: billing-cap\nkind: proposal\nstatus: proposed\npart_of: overview\nupdates: [billing-overview]\n---\n\n# Billing cap\n")
	writeDocsFixture(t, fresh, "docs/system/decisions/billing-model.md",
		"---\nread_when: \"Reading fixture.\"\nskip_when: \"Reading elsewhere.\"\nsubject: billing-model\nkind: decision\nstatus: proposed\npart_of: overview\ndecides_for: billing-cap\n---\n\n# Billing model\n")
	issues, err := docgraph.ValidateRepository(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 0 {
		t.Fatalf("fresh portable scaffold should validate: %#v", issues)
	}
	corpus, _, err := docgraph.LoadRepository(fresh)
	if err != nil {
		t.Fatal(err)
	}
	bySubject := map[string]string{}
	for _, doc := range corpus.Documents {
		bySubject[doc.Subject] = filepath.ToSlash(doc.Path)
	}
	for subject, want := range map[string]string{
		"billing-overview": "docs/system/domains/billing/billing-overview.md",
		"billing-cap":      "docs/system/proposals/billing-cap.md",
		"billing-model":    "docs/system/decisions/billing-model.md",
	} {
		if got := bySubject[subject]; got != want {
			t.Fatalf("subject %s resolves to %q, want %q", subject, got, want)
		}
	}
}
