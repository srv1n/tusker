package docgraph

import (
	"strings"
	"testing"
)

func loadCorpus(t *testing.T, root string) Corpus {
	t.Helper()
	corpus, _, err := LoadRepository(root)
	if err != nil {
		t.Fatalf("LoadRepository() error = %v", err)
	}
	return corpus
}

func TestFindRanksCanonicalFirst(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nkeywords: [system]\n---\n# Overview\n")
	writeDoc(t, root, "docs/system/orchestration.md", "---\nsubject: orchestration\nkeywords: [worktree, daemon]\npart_of: overview\n---\n# Orchestration\nHow workers run.\n")
	writeDoc(t, root, ".tusker/specs/resume-plan.md", "---\nsubject: resume-plan\nkeywords: [worktree]\npart_of: overview\n---\n# Resume plan\n")
	writeDoc(t, root, ".tusker/specs/decisions/resume-choice.md", "---\nsubject: resume-choice\nkeywords: [worktree]\npart_of: resume-plan\ndecides_for: .tusker/specs/resume-plan.md\n---\n# Resume choice\n")

	result := Find(loadCorpus(t, root), "worktree", FindOptions{})
	if len(result.Matches) == 0 {
		t.Fatalf("expected matches for worktree, got none; suggestions=%v", result.Suggestions)
	}
	kinds := []Kind{KindCanonical, KindSpec, KindDecision}
	for i, subject := range []string{"orchestration", "resume-plan", "resume-choice"} {
		if i >= len(result.Matches) {
			t.Fatalf("expected at least %d matches, got %d: %#v", i+1, len(result.Matches), result.Matches)
		}
		if result.Matches[i].Subject != subject {
			t.Fatalf("match %d = %q, want %q (kind %s); matches=%#v", i, result.Matches[i].Subject, subject, kinds[i], result.Matches)
		}
	}
	if result.Matches[0].Description == "" {
		t.Fatalf("first match has no description: %#v", result.Matches[0])
	}
}

func TestFindRanksTopicHubBeforeEqualLeafMatches(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nkeywords: [system]\n---\n# Overview\n")
	writeDoc(t, root, "docs/system/knowledge/00-index.md", "---\nsubject: knowledge-indexing\nkeywords: [knowledge indexing]\npart_of: overview\n---\n# Knowledge indexing\n")
	writeDoc(t, root, "docs/system/knowledge/leaf.md", "---\nsubject: extraction-cards\nkeywords: [knowledge indexing]\npart_of: knowledge-indexing\n---\n# Extraction cards\n")

	result := Find(loadCorpus(t, root), "knowledge indexing", FindOptions{})
	if len(result.Matches) < 2 {
		t.Fatalf("expected hub and leaf matches, got %#v", result.Matches)
	}
	if result.Matches[0].Subject != "knowledge-indexing" {
		t.Fatalf("topic hub should rank first, got %#v", result.Matches)
	}
}

func TestFindMatchesReadWhenMetadataAndIgnoresSkipWhen(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nkeywords: [system]\n---\n# Overview\n")
	writeDoc(t, root, "docs/system/storage.md", "---\nsubject: storage\npart_of: overview\nread_when: latency cost tradeoff\nskip_when: only when changing the login UI\n---\n# Storage\nCurrent storage behavior.\n")

	result := Find(loadCorpus(t, root), "latency cost", FindOptions{})
	if len(result.Matches) != 1 || result.Matches[0].Subject != "storage" {
		t.Fatalf("metadata-only query matches = %#v, want storage", result.Matches)
	}
	match := result.Matches[0]
	if match.ReadWhen != "latency cost tradeoff" {
		t.Fatalf("read_when = %q, want metadata value", match.ReadWhen)
	}
	if match.SkipWhen != "only when changing the login UI" {
		t.Fatalf("skip_when = %q, want metadata value", match.SkipWhen)
	}

	if result := Find(loadCorpus(t, root), "login UI", FindOptions{}); len(result.Matches) != 0 {
		t.Fatalf("skip_when was treated as a positive match: %#v", result.Matches)
	}
}

func TestFindResolvesTombstoneToSuccessor(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nkeywords: [system]\n---\n# Overview\n")
	writeDoc(t, root, "docs/system/old-runner.md", "---\nsubject: old-runner\nkeywords: [runner, dispatch]\npart_of: overview\nstatus: superseded\nsuperseded_by: new-runner\n---\n# Old runner\n")
	writeDoc(t, root, "docs/system/new-runner.md", "---\nsubject: new-runner\nkeywords: [runner, dispatch]\npart_of: overview\n---\n# New runner\n")

	result := Find(loadCorpus(t, root), "old-runner", FindOptions{})
	if len(result.Matches) == 0 {
		t.Fatalf("expected a match, got none; suggestions=%v", result.Suggestions)
	}
	first := result.Matches[0]
	if first.Subject != "new-runner" {
		t.Fatalf("superseded query did not resolve forward: got subject %q, want new-runner; matches=%#v", first.Subject, result.Matches)
	}
	if first.ResolvedFrom != "old-runner" {
		t.Fatalf("successor not marked as resolved from old-runner: %#v", first)
	}
}

func TestFindNoMatchSuggestsClosest(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nkeywords: [system]\n---\n# Overview\n")
	writeDoc(t, root, "docs/system/orchestration.md", "---\nsubject: orchestration\nkeywords: [worktree, daemon]\npart_of: overview\n---\n# Orchestration\n")
	writeDoc(t, root, ".tusker/specs/validation.md", "---\nsubject: validation\nkeywords: [lint, headers]\npart_of: overview\n---\n# Validation\n")

	result := Find(loadCorpus(t, root), "orchestraton", FindOptions{})
	if len(result.Matches) != 0 {
		t.Fatalf("expected no matches for a misspelled query, got %#v", result.Matches)
	}
	if len(result.Suggestions) == 0 {
		t.Fatalf("no-match query returned no suggestions")
	}
	if result.Suggestions[0] != "orchestration" {
		t.Fatalf("closest suggestion = %q, want orchestration; suggestions=%v", result.Suggestions[0], result.Suggestions)
	}
	for _, suggestion := range result.Suggestions {
		if strings.TrimSpace(suggestion) == "" {
			t.Fatalf("empty suggestion in %v", result.Suggestions)
		}
	}
}

func TestFindCitesTheFileLineOfTheBestLine(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\n---\n# Overview\n")
	writeDoc(t, root, "docs/system/queue.md", "---\nsubject: queue\npart_of: overview\n---\n# Queue\n\nIntro.\n\nThe wombat lane drains first.\n")
	result := Find(loadCorpus(t, root), "wombat", FindOptions{})
	if len(result.Matches) != 1 || result.Matches[0].Line != "The wombat lane drains first." || result.Matches[0].LineNumber != 9 {
		t.Fatalf("best line must carry its file line (9): %#v", result.Matches)
	}
}

func TestOutlineListsHeadingsWithFileLinesAndSectionSizes(t *testing.T) {
	text := "---\nsubject: guide\n---\n# Guide\nintro\n## One\na\nb\n### Deep\nc\n## Two\n```\n# not a heading\n```\nz\n"
	doc, err := ParseDocHeaders("docs/system/guide.md", []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	entries, total := Outline(doc)
	want := []OutlineEntry{
		{Line: 4, EndLine: 15, Lines: 12, Heading: "# Guide"},
		{Line: 6, EndLine: 10, Lines: 5, Heading: "## One"},
		{Line: 9, EndLine: 10, Lines: 2, Heading: "### Deep"},
		{Line: 11, EndLine: 15, Lines: 5, Heading: "## Two"},
	}
	if total != 15 || len(entries) != len(want) {
		t.Fatalf("total=%d entries=%#v", total, entries)
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Fatalf("entry %d = %#v, want %#v", i, entries[i], want[i])
		}
	}
}

func TestStemWordMeetsInflectionsAndDerivations(t *testing.T) {
	for _, group := range [][]string{
		{"publish", "publishes", "publishing", "published", "publication", "publications", "publisher"},
		{"expire", "expires", "expired", "expiry", "expiring", "expiration"},
		{"concurrent", "concurrency", "concurrently"},
		{"hydrate", "hydrates", "hydration"},
		{"create", "created", "creation"},
		{"head", "heads"},
		{"cursor", "cursors"},
	} {
		want := StemWord(group[0])
		for _, word := range group {
			if got := StemWord(word); got != want {
				t.Errorf("StemWord(%q) = %q, want %q (the stem of %q)", word, got, want, group[0])
			}
		}
	}
	for _, word := range []string{"access", "address", "status", "api", "head", "token"} {
		if got := StemWord(word); got != word {
			t.Errorf("StemWord(%q) = %q, want it whole", word, got)
		}
	}
	if StemWord("publish") == StemWord("public") {
		t.Errorf("publish and public must not share a stem")
	}
}

// rankOf is the 1-based position of subject in the matches, 0 when absent.
func rankOf(result FindResult, subject string) int {
	for i, match := range result.Matches {
		if match.Subject == subject {
			return i + 1
		}
	}
	return 0
}

func TestFindPublishHeadConcurrentRanksTheHeadRaceDecision(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nkeywords: [system]\n---\n# Overview\n")
	// The decision as it was written: "publication head" in the keywords, the
	// word "publish" and "concurrent" only in the body.
	writeDoc(t, root, "docs/system/operations/d-172-boxes-are-disposable.md", "---\nkind: decision\nsubject: d-172-boxes-are-disposable\nstatus: accepted\npart_of: overview\nkeywords: [\"stateless serving\", \"worker boxes\", \"publication head\", \"job lease\", \"object storage\"]\nread_when: \"You add a box role or decide where a piece of state lives.\"\n---\n# D-172 Boxes are disposable; object storage holds all durable state\n\nPublication heads are numbered files written create-only. A publish creates n+1; if two publishers race, exactly one wins. The probe checks that exactly 1 concurrent claimant wins.\n")
	writeDoc(t, root, "docs/system/source-lifecycle/publish-10k-breakdown.md", "---\nkind: evidence\nsubject: publish-10k-breakdown\nstatus: final\npart_of: overview\nread_when: \"Looking for where the 390 s of the 10k publish goes.\"\n---\n# Where the 390 s of the 10k publish goes\n\nThe head write is 0.2 s. Publish stages run one after another, not concurrent.\n")
	writeDoc(t, root, "docs/system/source-lifecycle/save-10k-timings.md", "---\nkind: evidence\nsubject: save-10k-timings\nstatus: final\npart_of: overview\nread_when: \"Save and publish timings.\"\n---\n# Save and publish timings\n\nA fresh Save published in 37 minutes. The head moved once. Parse ran concurrent with embed.\n")
	writeDoc(t, root, "docs/system/source-lifecycle/publish-steps.md", "---\nkind: decision\nsubject: publish-steps\nstatus: accepted\npart_of: overview\nkeywords: [publish]\nread_when: \"Changing how items are published.\"\n---\n# Publish steps\n\nOne publisher per index. The head is read last. Concurrent publishers queue.\n")
	writeDoc(t, root, "docs/system/source-lifecycle/findings.md", "---\nsubject: source-lifecycle-findings\nstatus: current\npart_of: overview\nread_when: \"Asking what publish measurements we ran.\"\n---\n# Findings\n\nPublish, head and concurrent runs are listed.\n")

	result := Find(loadCorpus(t, root), "publish head concurrent", FindOptions{})
	if rank := rankOf(result, "d-172-boxes-are-disposable"); rank < 1 || rank > 3 {
		t.Fatalf("the publication-head race decision ranks %d for \"publish head concurrent\", want top 3: %#v", rank, result.Matches)
	}
}

func TestFindHydrateTokenCursorExpiryRanksTheAddressFirstDecision(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nkeywords: [system]\n---\n# Overview\n")
	writeDoc(t, root, "docs/system/ki/d-091-address-first-access.md", "---\nkind: decision\nsubject: d-091-address-first-access\nstatus: accepted\npart_of: overview\nkeywords: [\"address-first\", \"hydrate ref\", \"ttl\", \"expiry\", \"cursor\", \"sealed capability\"]\nread_when: \"You need why hydration is by address and which tokens still expire.\"\n---\n# D-091 Address-first access; the cursor is the only sealed capability\n\nv1 issues no hydrate_ref tickets. Tokens were the largest field. The 15-minute lifetime applies only to cursors.\n")
	writeDoc(t, root, "docs/system/ki/d-048-cursors-and-hydrate-refs-are-sealed.md", "---\nkind: decision\nsubject: d-048-cursors-and-hydrate-refs-are-sealed\nstatus: accepted\npart_of: overview\nread_when: \"You need why cursors and hydration references are sealed expiring tokens.\"\n---\n# D-048 Cursors and hydrate refs are sealed, expiring capability tokens\n\nEach token carries an expiry.\n")
	writeDoc(t, root, "docs/system/ki/plain-cursors.md", "---\nkind: proposal\nsubject: plain-cursors\nstatus: proposed\npart_of: overview\nread_when: \"Planning plain cursors.\"\n---\n# Plain cursors\n\nA hydrate call takes a cursor; the token has an expiry.\n")
	writeDoc(t, root, "docs/system/ki/spec-07.md", "---\nsubject: spec-07\nstatus: current\npart_of: overview\nread_when: \"Phase 3 retrieval.\"\n---\n# Retrieval and hydration\n\nCursor, hydrate and token expiry are described in the contracts.\n")

	result := Find(loadCorpus(t, root), "hydrate token cursor expiry", FindOptions{})
	if rank := rankOf(result, "d-091-address-first-access"); rank < 1 || rank > 3 {
		t.Fatalf("the address-first decision ranks %d for \"hydrate token cursor expiry\", want top 3: %#v", rank, result.Matches)
	}
}

func TestFindFallsBackToAnyTermWhenEveryTermHitIsBodyOnly(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nkeywords: [system]\n---\n# Overview\n")
	// Holds three of four terms in keywords and read_when; never says "expiry".
	writeDoc(t, root, "docs/system/ki/d-091.md", "---\nkind: decision\nsubject: d-091\nstatus: accepted\npart_of: overview\nkeywords: [\"hydrate ref\", cursor]\nread_when: \"Why hydrate refs are not issued.\"\n---\n# Address-first access\n\nv1 issues no tickets. The token is the cursor.\n")
	// The only document with every term, and only in its body.
	writeDoc(t, root, "docs/system/ki/notes.md", "---\nsubject: notes\nstatus: current\npart_of: overview\nread_when: \"Meeting notes.\"\n---\n# Notes\n\nWe talked about hydrate, then the token, the cursor and its expiry.\n")

	result := Find(loadCorpus(t, root), "hydrate token cursor expiry", FindOptions{})
	if len(result.Matches) < 2 || result.Matches[0].Subject != "d-091" {
		t.Fatalf("a body-only all-terms hit must not outrank a keyword hit on three terms: %#v", result.Matches)
	}
	if result.AnyTerm {
		t.Fatalf("one document held every term, so the answer is not any-term: %#v", result)
	}
}

func TestFindAnyTermAnswerSaysNoDocumentHoldsEveryTerm(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nkeywords: [system]\n---\n# Overview\n")
	writeDoc(t, root, "docs/system/a.md", "---\nsubject: alpha\nstatus: current\npart_of: overview\nkeywords: [lease]\n---\n# Alpha\n")
	writeDoc(t, root, "docs/system/b.md", "---\nsubject: beta\nstatus: current\npart_of: overview\nkeywords: [quota]\n---\n# Beta\n")

	result := Find(loadCorpus(t, root), "lease quota", FindOptions{})
	if !result.AnyTerm || len(result.Matches) != 2 {
		t.Fatalf("no document holds both terms: %#v", result)
	}
}
