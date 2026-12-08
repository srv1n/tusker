package docgraph

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const shapedDocsYAML = "home: docs/system\ndomains: [indexing, ops]\nbaseline: .tusker/docs-baseline.txt\n"

func shapedHeader(kind, subject, domain, status, extra string) string {
	return "---\nkind: " + kind + "\nsubject: " + subject + "\ndomain: " + domain + "\ntopics: [quality]\nstatus: " + status +
		"\nkeywords: [EmbeddingGemma]\nread_when: \"Reading fixture.\"\nskip_when: \"Reading elsewhere.\"\n" + extra + "---\n"
}

// shapedRepo is a git repo with a docs config, one valid domain with a
// findings page, a linked evidence doc and its raw folder.
func shapedRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	writeDoc(t, root, DocsConfigRelPath, shapedDocsYAML)
	writeDoc(t, root, "README.md", "# Repo\n")
	writeDoc(t, root, "docs/system/indexing/findings.md", shapedHeader("doc", "indexing-findings", "indexing", "current", "")+
		"# Findings\n\n| question | answer | evidence |\n|---|---|---|\n| width? | 768 | gemma-width-20261127 |\n")
	writeDoc(t, root, "docs/system/indexing/gemma-width-20261127.md", shapedHeader("evidence", "gemma-width-20261127", "indexing", "final",
		"question: \"Which width?\"\nverdict: \"768 at 4-bit matches today.\"\ndate: 2026-11-27\nraw: [docs/system/indexing/evidence/gemma-width-20261127/]\n")+
		"# Gemma width\n\nnDCG@10 for EmbeddingGemma at 768 dims was 0.71.\n")
	writeDoc(t, root, "docs/system/indexing/evidence/gemma-width-20261127/rows.md", "raw rows, not a document\n")
	writeDoc(t, root, "docs/system/ops/box-rule.md", shapedHeader("decision", "box-rule", "ops", "accepted", "decided_by: Sarav\ncreated: 2026-11-01\n")+"# Box rule\n")
	return root
}

func lintCodes(t *testing.T, root string, only []string) (LintReport, map[string][]string) {
	t.Helper()
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Lint(root, cfg, only)
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string][]string{}
	for _, issue := range report.Errors {
		codes[issue.Path] = append(codes[issue.Path], issue.Code)
	}
	return report, codes
}

func TestLintShapedRepoIsClean(t *testing.T) {
	report, codes := lintCodes(t, shapedRepo(t), nil)
	if len(report.Errors) != 0 {
		t.Fatalf("clean shaped repo reported errors: %v", codes)
	}
	if report.Documents != 3 {
		t.Fatalf("raw data must not be a document: %d documents", report.Documents)
	}
}

func TestLintReportsEachShapeRule(t *testing.T) {
	root := shapedRepo(t)
	writeDoc(t, root, "docs/plans/notes.md", "# loose notes\n")
	writeDoc(t, root, "docs/system/ops/wrong-folder.md", shapedHeader("doc", "wrong-folder", "indexing", "current", ""))
	writeDoc(t, root, "docs/system/ops/bad-topics.md", strings.Replace(shapedHeader("doc", "bad-topics", "ops", "current", ""), "[quality]", "[quality, cost, build, deploy, bugs]", 1))
	writeDoc(t, root, "docs/system/ops/named.md", shapedHeader("doc", "other-name", "ops", "current", ""))
	writeDoc(t, root, "docs/system/ops/no-ruler.md", shapedHeader("decision", "no-ruler", "ops", "accepted", ""))
	writeDoc(t, root, "docs/system/indexing/unlinked-run.md", shapedHeader("evidence", "unlinked-run", "indexing", "final", "question: q\nverdict: v\ndate: 2026-12-01\nraw: [s3://bucket/key]\n"))
	writeDoc(t, root, "docs/system/indexing/thin-evidence.md", shapedHeader("evidence", "thin-evidence", "indexing", "superseded", "superseded_by: gemma-width-20261127\n"))
	writeDoc(t, root, "docs/system/indexing/evidence/orphan-run/data.json", "{}")

	_, codes := lintCodes(t, root, nil)
	want := map[string]string{
		"docs/plans/notes.md":                      "DOC_OUTSIDE_HOME",
		"docs/system/ops/wrong-folder.md":          "DOC_DOMAIN_INVALID",
		"docs/system/ops/bad-topics.md":            "DOC_TOPICS_INVALID",
		"docs/system/ops/named.md":                 "DOC_SUBJECT_FILENAME",
		"docs/system/ops/no-ruler.md":              "DOC_REQUIRED_FIELD_MISSING",
		"docs/system/indexing/unlinked-run.md":     "DOC_EVIDENCE_UNLINKED",
		"docs/system/indexing/thin-evidence.md":    "DOC_REQUIRED_FIELD_MISSING",
		"docs/system/indexing/evidence/orphan-run": "DOC_RAW_ORPHAN",
	}
	for path, code := range want {
		if !containsFold(codes[path], code) {
			t.Errorf("%s: want %s, got %v", path, code, codes[path])
		}
	}
	if len(codes["README.md"]) != 0 {
		t.Errorf("allowed README reported: %v", codes["README.md"])
	}
}

func TestLintBaselineAndStagedScope(t *testing.T) {
	root := shapedRepo(t)
	writeDoc(t, root, "docs/plans/old.md", "# old\n")
	writeDoc(t, root, "docs/plans/new.md", "# new\n")
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteBaseline(root, cfg, []string{"docs/plans/old.md"}, true); err != nil {
		t.Fatal(err)
	}
	if err := WriteBaseline(root, cfg, []string{"docs/plans/old.md"}, true); err == nil {
		t.Fatal("init-baseline overwrote an existing baseline")
	}
	report, codes := lintCodes(t, root, nil)
	if len(codes["docs/plans/old.md"]) != 0 || report.Baselined != 1 || len(codes["docs/plans/new.md"]) == 0 {
		t.Fatalf("baseline not applied: baselined=%d codes=%v", report.Baselined, codes)
	}
	if err := WriteBaseline(root, cfg, report.Violating, false); err == nil || !strings.Contains(err.Error(), "only shrink") {
		t.Fatalf("update-baseline added a file: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "docs/plans/old.md")); err != nil {
		t.Fatal(err)
	}
	report, _ = lintCodes(t, root, nil)
	if len(report.BaselineClean) != 1 {
		t.Fatalf("fixed baseline entry not reported clean: %v", report.BaselineClean)
	}
	if err := WriteBaseline(root, cfg, nil, false); err != nil {
		t.Fatalf("shrinking update refused: %v", err)
	}

	staged, codes := lintCodes(t, root, []string{"docs/system/indexing/findings.md"})
	if len(staged.Errors) != 0 || len(codes) != 0 {
		t.Fatalf("staged lint reported files outside the staged set: %v", codes)
	}
}

func TestLintWithoutConfigKeepsLegacyRules(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, "docs/plans/notes.md", "# loose\n")
	writeDoc(t, root, "docs/system/00-overview.md", "---\nsubject: overview\nread_when: r\nskip_when: s\nstatus: canonical\ncode_conformance: not_applicable\n---\n# Overview\n")
	report, codes := lintCodes(t, root, nil)
	if len(report.Errors) != 0 {
		t.Fatalf("unconfigured repo got shape errors: %v", codes)
	}
}

func TestFindFullTextFiltersAndBestLine(t *testing.T) {
	root := shapedRepo(t)
	writeDoc(t, root, "docs/system/indexing/old-width.md", shapedHeader("evidence", "old-width", "indexing", "superseded", "superseded_by: gemma-width-20261127\nquestion: q\nverdict: v\ndate: 2026-10-01\nraw: [x]\n")+"Old nDCG run.\n")
	corpus := loadCorpus(t, root)

	result := Find(corpus, "ndcg", FindOptions{})
	if len(result.Matches) != 1 || result.Matches[0].Subject != "gemma-width-20261127" {
		t.Fatalf("body search = %#v", result.Matches)
	}
	match := result.Matches[0]
	if match.Kind != KindEvidence || match.Status != "final" || !strings.Contains(match.Line, "nDCG@10") {
		t.Fatalf("hit lacks kind/status/best line: %#v", match)
	}
	if all := Find(corpus, "ndcg", FindOptions{Status: "all"}); len(all.Matches) != 2 {
		t.Fatalf("--status all should include superseded: %#v", all.Matches)
	}
	if none := Find(corpus, "ndcg", FindOptions{Domain: "ops"}); len(none.Matches) != 0 {
		t.Fatalf("domain filter ignored: %#v", none.Matches)
	}
	if kinds := Find(corpus, "ndcg", FindOptions{Kind: "decision"}); len(kinds.Matches) != 0 {
		t.Fatalf("kind filter ignored: %#v", kinds.Matches)
	}
	ranked := Find(corpus, "gemma", FindOptions{Topic: "quality"})
	if len(ranked.Matches) < 2 || ranked.Matches[0].Subject != "gemma-width-20261127" {
		t.Fatalf("subject hit should outrank body/keyword hits: %#v", ranked.Matches)
	}
}

func TestDomainMapsAreDeterministicAndRouteEvidenceThroughFindings(t *testing.T) {
	root := shapedRepo(t)
	files, err := MapFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	if strings.Join(paths, ",") != "docs/system/INDEX.md,docs/system/indexing/INDEX.md,docs/system/ops/INDEX.md" {
		t.Fatalf("map files = %v", paths)
	}
	top := files["docs/system/INDEX.md"]
	for _, want := range []string{"## indexing", "[Findings](indexing/findings.md)", "**Decisions**", "| [box-rule](ops/box-rule.md) | Reading fixture. |"} {
		if !strings.Contains(top, want) {
			t.Fatalf("top-level map missing %q:\n%s", want, top)
		}
	}
	if strings.Contains(top, "gemma-width-20261127") {
		t.Fatalf("evidence listed on the top-level map:\n%s", top)
	}
	if domain := files["docs/system/indexing/INDEX.md"]; !strings.Contains(domain, "## quality") || !strings.Contains(domain, "[gemma-width-20261127](gemma-width-20261127.md) | evidence | final |") {
		t.Fatalf("domain index:\n%s", domain)
	}
	again, _ := MapFiles(root)
	if again["docs/system/INDEX.md"] != top {
		t.Fatal("map output is not deterministic")
	}
	writeDoc(t, root, "docs/system/00-overview.md", "---\nkind: doc\nsubject: overview\nstatus: current\n---\n# Overview\n")
	if err := WriteDocsMap(root); err != nil {
		if _, malformed := err.(*MapError); !malformed {
			t.Fatal(err)
		}
	}
	if report, codes := lintCodes(t, root, []string{"docs/system/INDEX.md", "docs/system/indexing/INDEX.md"}); len(report.Errors) != 0 {
		t.Fatalf("generated maps were linted as documents: %v", codes)
	}
}

func TestLintFlagsScratchLinks(t *testing.T) {
	root := shapedRepo(t)
	writeDoc(t, root, "docs/system/ops/box-rule.md", shapedHeader("decision", "box-rule", "ops", "accepted", "decided_by: Sarav\ncreated: 2026-11-01\n")+
		"# Box rule\n\nLogs were in .tusker/scratch/night-fixes/out.log.\n")
	_, codes := lintCodes(t, root, nil)
	if got := codes["docs/system/ops/box-rule.md"]; len(got) != 1 || got[0] != "DOC_SCRATCH_LINK" {
		t.Fatalf("scratch link not reported: %v", codes)
	}
}

func TestLintAllowsScratchPlaceholders(t *testing.T) {
	root := shapedRepo(t)
	writeDoc(t, root, "docs/system/ops/scratch-rule.md", shapedHeader("decision", "scratch-rule", "ops", "accepted", "decided_by: Sarav\ncreated: 2026-11-01\n")+
		"# Scratch rule\n\nLogs go in .tusker/scratch/<TASK-ID>/ and nothing durable lives in .tusker/scratch/.\n")
	_, codes := lintCodes(t, root, nil)
	if got := codes["docs/system/ops/scratch-rule.md"]; len(got) != 0 {
		t.Fatalf("scratch placeholder reported as a link: %v", got)
	}
}
