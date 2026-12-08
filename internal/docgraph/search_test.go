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
