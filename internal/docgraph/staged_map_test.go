package docgraph

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func stagedBlob(t *testing.T, root, rel string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", root, "show", ":"+rel).Output()
	if err != nil {
		t.Fatalf("git show :%s: %v", rel, err)
	}
	return string(out)
}

// Another lane's unstaged doc on a shared checkout must not reach the map a
// commit carries, and its unstaged map edits must survive.
func TestWriteStagedDocsMapRendersFromTheIndex(t *testing.T) {
	root := committedShapedRepo(t)
	mine := "docs/system/ops/new-rule.md"
	writeDoc(t, root, mine, shapedHeader("decision", "new-rule", "ops", "accepted", "decided_by: Sarav\ncreated: 2026-11-01\n")+"# New rule\n")
	runGit(t, root, "add", mine)
	writeDoc(t, root, "docs/system/ops/their-draft.md", shapedHeader("doc", "their-draft", "ops", "current", "")+"# Their draft\n")
	// The other lane also regenerated the top map in the working tree.
	if err := WriteDocsMap(root); err != nil {
		t.Fatal(err)
	}
	theirMap, err := os.ReadFile(filepath.Join(root, IndexRelPath))
	if err != nil {
		t.Fatal(err)
	}
	// The ops index in the working tree still equals the committed copy.
	runGit(t, root, "checkout", "--", "docs/system/ops/INDEX.md")

	result, err := WriteStagedDocsMap(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(result.Staged, ",") != IndexRelPath+",docs/system/ops/INDEX.md" || strings.Join(result.WorkingTree, ",") != "docs/system/ops/INDEX.md" {
		t.Fatalf("result = %#v", result)
	}
	if codes := stagedCodes(t, root); len(codes) != 0 {
		t.Fatalf("staged map still fails the hook: %v", codes)
	}
	for _, rel := range []string{IndexRelPath, "docs/system/ops/INDEX.md"} {
		staged := stagedBlob(t, root, rel)
		if strings.Contains(staged, "their-draft") || !strings.Contains(staged, "new-rule") {
			t.Fatalf("%s staged from the wrong tree:\n%s", rel, staged)
		}
	}
	if now, _ := os.ReadFile(filepath.Join(root, IndexRelPath)); string(now) != string(theirMap) {
		t.Fatal("working-tree map with unstaged edits was overwritten")
	}
	if now, _ := os.ReadFile(filepath.Join(root, "docs/system/ops/INDEX.md")); string(now) != stagedBlob(t, root, "docs/system/ops/INDEX.md") {
		t.Fatal("clean working-tree map not updated")
	}
	if again, err := WriteStagedDocsMap(root); err != nil || len(again.Staged)+len(again.Removed) != 0 {
		t.Fatalf("second run changed the index: %#v %v", again, err)
	}
}

func TestWriteStagedDocsMapRemovesAnEmptiedDomainIndex(t *testing.T) {
	root := committedShapedRepo(t)
	runGit(t, root, "rm", "-q", "docs/system/ops/box-rule.md")
	result, err := WriteStagedDocsMap(root)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(result.Removed, ",") != "docs/system/ops/INDEX.md" {
		t.Fatalf("result = %#v", result)
	}
	if _, err := os.Stat(filepath.Join(root, "docs/system/ops/INDEX.md")); !os.IsNotExist(err) {
		t.Fatalf("clean working-tree index kept: %v", err)
	}
	if codes := stagedCodes(t, root); len(codes) != 0 {
		t.Fatalf("staged deletion still fails the hook: %v", codes)
	}
}
