package docgraph

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const coversDocsYAML = `home: docs/system
domains:
  - name: indexing
    covers: "Cards and Lance indexes.
      Not: ops."
  - ops
baseline: .tusker/docs-baseline.txt
`

func TestLoadConfigReadsDomainCoversInBothForms(t *testing.T) {
	root := t.TempDir()
	writeDoc(t, root, DocsConfigRelPath, coversDocsYAML)
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.Domains, ",") != "indexing,ops" {
		t.Fatalf("domains = %v", cfg.Domains)
	}
	if cfg.Covers["indexing"] != "Cards and Lance indexes. Not: ops." || cfg.Covers["ops"] != "" {
		t.Fatalf("covers = %#v", cfg.Covers)
	}
	for _, bad := range []string{
		"domains:\n  - covers: \"no name\"\n",
		"domains:\n  - name: ops\n    scope: \"typo\"\n",
		"domains:\n  - name: Ops Team\n",
		"domains:\n  - [ops]\n",
	} {
		writeDoc(t, root, DocsConfigRelPath, bad)
		if _, err := LoadConfig(root); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestDocsMapAndTreeShowCovers(t *testing.T) {
	root := shapedRepo(t)
	writeDoc(t, root, DocsConfigRelPath, coversDocsYAML)
	if err := WriteDocsMap(root); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{IndexRelPath, "docs/system/indexing/INDEX.md"} {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "Cards and Lance indexes. Not: ops.") {
			t.Fatalf("%s lacks the covers line:\n%s", rel, data)
		}
	}

	corpus, _, err := LoadRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	tree := BuildTree(corpus, cfg)
	if tree.Documents != 3 || len(tree.Domains) != 2 || tree.Domains[0].Documents != 2 || tree.Domains[1].Documents != 1 {
		t.Fatalf("tree = %#v", tree)
	}
	rendered := tree.Render()
	for _, want := range []string{"indexing/ 2: Cards and Lance indexes. Not: ops.", "ops/ 1: topics quality 1"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("tree lacks %q:\n%s", want, rendered)
		}
	}
}

func TestDomainTreeListsLiveDocsAndCountsTheRest(t *testing.T) {
	root := shapedRepo(t)
	for i := range DomainTreeTopicLimit + 2 {
		subject := fmt.Sprintf("note-%02d", i)
		writeDoc(t, root, "docs/system/indexing/"+subject+".md", shapedHeader("doc", subject, "indexing", "current", "summary: \"Note number "+subject+".\"\n")+"# Note\n")
	}
	writeDoc(t, root, "docs/system/indexing/deep/nested.md", shapedHeader("doc", "nested", "indexing", "current", "")+"# Nested layout notes\n")
	writeDoc(t, root, "docs/system/indexing/old-way.md", shapedHeader("doc", "old-way", "indexing", "superseded", "superseded_by: note-00\n")+"# Old\n")
	corpus, _, err := LoadRepository(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(root)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := BuildDomainTree(corpus, cfg, "indexing", "")
	if err != nil {
		t.Fatal(err)
	}
	if tree.Findings != "docs/system/indexing/findings.md" || tree.Evidence != 1 || tree.Superseded != 1 {
		t.Fatalf("counts = %#v", tree)
	}
	if len(tree.Folders) != 1 || tree.Folders[0].Path != "docs/system/indexing/deep/" {
		t.Fatalf("folders = %#v", tree.Folders)
	}
	if len(tree.Groups) != 1 || len(tree.Groups[0].Documents) != DomainTreeTopicLimit || tree.Groups[0].More != 3 {
		t.Fatalf("groups = %#v", tree.Groups)
	}
	rendered := tree.Render()
	for _, want := range []string{"quality (13)", "note-00 [doc current] Note number note-00.", "… 3 more: tusker docs tree --domain indexing --topic quality", "1 evidence (see findings), 1 superseded"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("domain tree lacks %q:\n%s", want, rendered)
		}
	}
	narrowed, err := BuildDomainTree(corpus, cfg, "indexing", "quality")
	if err != nil || len(narrowed.Groups[0].Documents) != 13 || narrowed.Groups[0].More != 0 {
		t.Fatalf("topic did not lift the limit: %#v %v", narrowed.Groups, err)
	}
	if _, err := BuildDomainTree(corpus, cfg, "nowhere", ""); err == nil {
		t.Fatal("unknown domain accepted")
	}
}
