package docgraph

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// committedShapedRepo is shapedRepo with a fresh docs map and a baseline,
// committed.
func committedShapedRepo(t *testing.T) string {
	t.Helper()
	root := shapedRepo(t)
	writeDoc(t, root, "docs/plans/old.md", "# predates the shape\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteBaseline(root, cfg, []string{"docs/plans/old.md"}, true); err != nil {
		t.Fatal(err)
	}
	if err := WriteDocsMap(root); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "base")
	return root
}

func commitAll(t *testing.T, root, message string) {
	t.Helper()
	runGit(t, root, "add", "-A")
	runGit(t, root, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", message)
}

func stagedCodes(t *testing.T, root string) map[string][]string {
	t.Helper()
	report, err := LintStaged(root)
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string][]string{}
	for _, issue := range report.Errors {
		codes[issue.Path] = append(codes[issue.Path], issue.Code)
	}
	return codes
}

func TestLintStagedReadsTheIndexNotTheWorkingTree(t *testing.T) {
	root := committedShapedRepo(t)
	if codes := stagedCodes(t, root); len(codes) != 0 {
		t.Fatalf("clean commit reported: %v", codes)
	}
	bad := "docs/system/ops/named.md"
	writeDoc(t, root, bad, shapedHeader("doc", "other-name", "ops", "current", "")+"# Named\n")
	runGit(t, root, "add", bad)
	// Fixed in the working tree only: the commit would still carry the bad copy.
	writeDoc(t, root, bad, shapedHeader("doc", "named", "ops", "current", "")+"# Named\n")
	if codes := stagedCodes(t, root); !containsFold(codes[bad], "DOC_SUBJECT_FILENAME") {
		t.Fatalf("staged content not linted: %v", codes)
	}
}

func TestLintStagedCatchesDeletions(t *testing.T) {
	root := committedShapedRepo(t)
	writeDoc(t, root, "docs/system/ops/old-rule.md", shapedHeader("decision", "old-rule", "ops", "superseded", "decided_by: Sarav\ncreated: 2026-11-01\nsuperseded_by: box-rule\n")+"# Old rule\n")
	if err := WriteDocsMap(root); err != nil {
		t.Fatal(err)
	}
	commitAll(t, root, "add old rule")

	runGit(t, root, "rm", "-q", "docs/system/ops/box-rule.md")
	runGit(t, root, "rm", "-q", "docs/system/indexing/findings.md")
	codes := stagedCodes(t, root)
	if !containsFold(codes["docs/system/ops/old-rule.md"], "DOC_TOMBSTONE_SUCCESSOR_NOT_FOUND") {
		t.Fatalf("deleted superseded_by target passed: %v", codes)
	}
	if !containsFold(codes["docs/system/indexing/gemma-width-20261127.md"], "DOC_EVIDENCE_UNLINKED") {
		t.Fatalf("deleted findings page passed: %v", codes)
	}
}

func TestLintStagedRefusesBaselineGrowthAndMoves(t *testing.T) {
	root := committedShapedRepo(t)
	writeDoc(t, root, "docs/plans/new.md", "# new\n")
	writeDoc(t, root, ".tusker/docs-baseline.txt", "docs/plans/old.md\ndocs/plans/new.md\n")
	runGit(t, root, "add", "-A")
	codes := stagedCodes(t, root)
	if !containsFold(codes["docs/plans/new.md"], "DOC_BASELINE_GROWN") || !containsFold(codes["docs/plans/new.md"], "DOC_OUTSIDE_HOME") {
		t.Fatalf("baseline grown through a commit: %v", codes)
	}

	runGit(t, root, "reset", "-q", "--hard")
	runGit(t, root, "clean", "-qfd")
	writeDoc(t, root, ".tusker/other-baseline.txt", "docs/plans/old.md\ndocs/plans/new.md\n")
	writeDoc(t, root, "docs/plans/new.md", "# new\n")
	writeDoc(t, root, DocsConfigRelPath, strings.Replace(shapedDocsYAML, ".tusker/docs-baseline.txt", ".tusker/other-baseline.txt", 1))
	runGit(t, root, "add", "-A")
	codes = stagedCodes(t, root)
	if !containsFold(codes[DocsConfigRelPath], "DOC_BASELINE_MOVED") || !containsFold(codes["docs/plans/new.md"], "DOC_BASELINE_GROWN") {
		t.Fatalf("baseline repointed through a commit: %v", codes)
	}
}

// A baselined path deleted in one commit does not exempt a new file created
// at the same path later.
func TestLintStagedDropsExemptionOfDeletedBaselinePath(t *testing.T) {
	root := committedShapedRepo(t)
	runGit(t, root, "rm", "-q", "docs/plans/old.md")
	runGit(t, root, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "core.hooksPath=/dev/null", "commit", "-q", "-m", "delete old")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if baseline, _, err := ReadBaseline(root, cfg); err != nil || baseline["docs/plans/old.md"] {
		t.Fatalf("deleted baseline path still exempt: %v %v", baseline, err)
	}
	writeDoc(t, root, "docs/plans/old.md", "# a new file at an old path\n")
	runGit(t, root, "add", "docs/plans/old.md")
	if codes := stagedCodes(t, root); !containsFold(codes["docs/plans/old.md"], "DOC_OUTSIDE_HOME") {
		t.Fatalf("new file inherited a deleted path's exemption: %v", codes)
	}
}

func TestLintStagedRequiresAStagedMapThatMatchesStagedDocs(t *testing.T) {
	root := committedShapedRepo(t)
	doc := "docs/system/ops/new-rule.md"
	writeDoc(t, root, doc, shapedHeader("decision", "new-rule", "ops", "accepted", "decided_by: Sarav\ncreated: 2026-11-01\n")+"# New rule\n")
	runGit(t, root, "add", doc)
	if codes := stagedCodes(t, root); !containsFold(codes[IndexRelPath], "DOCS_MAP_STALE") {
		t.Fatalf("stale staged map passed: %v", codes)
	}
	// An unstaged doc on disk leaks into a map rendered from disk; the
	// staged check must reject that map too.
	writeDoc(t, root, "docs/system/ops/unstaged.md", shapedHeader("doc", "unstaged", "ops", "current", "")+"# Unstaged\n")
	if err := WriteDocsMap(root); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", IndexRelPath, "docs/system/ops/INDEX.md")
	if codes := stagedCodes(t, root); !containsFold(codes["docs/system/ops/INDEX.md"], "DOCS_MAP_STALE") {
		t.Fatalf("map with unstaged docs passed: %v", codes)
	}
	if err := os.Remove(filepath.Join(root, "docs/system/ops/unstaged.md")); err != nil {
		t.Fatal(err)
	}
	if err := WriteDocsMap(root); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", IndexRelPath, "docs/system/ops/INDEX.md")
	if codes := stagedCodes(t, root); len(codes) != 0 {
		t.Fatalf("matching staged map reported: %v", codes)
	}
}

func TestDocsMapDeletesStaleDomainIndexes(t *testing.T) {
	root := committedShapedRepo(t)
	stale := "docs/system/retired/INDEX.md"
	writeDoc(t, root, stale, docsMapBeginMarker+"\n# retired: all documents\n"+docsMapEndMarker+"\n")
	authored := "docs/system/notes/INDEX.md"
	writeDoc(t, root, authored, "# hand-written index\n")
	issues, err := CheckDocsMapFresh(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 || issues[0].Path != stale || issues[0].Code != "DOCS_MAP_STALE" {
		t.Fatalf("stale domain index not flagged: %#v", issues)
	}
	if err := WriteDocsMap(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, stale)); !os.IsNotExist(err) {
		t.Fatalf("stale domain index kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, authored)); err != nil {
		t.Fatalf("authored index removed: %v", err)
	}
}

func TestLoadConfigRejectsEscapingBaselineAndNonSlugDomains(t *testing.T) {
	for _, yaml := range []string{
		"domains: [ops]\nbaseline: /etc/baseline.txt\n",
		"domains: [ops]\nbaseline: ../outside.txt\n",
		"domains: [Ops Team]\n",
		"domains: [../ops]\n",
	} {
		root := t.TempDir()
		writeDoc(t, root, DocsConfigRelPath, yaml)
		if _, err := LoadConfig(root); err == nil {
			t.Errorf("accepted %q", yaml)
		}
	}
}
