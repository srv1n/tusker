package docgraph

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func wellFormedCorpus(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeDoc(t, root, "docs/system/00-overview.md",
		"---\ntitle: \"System overview\"\nsubject: overview\nstatus: canonical\n---\n\n# Overview\n\nIntro.\n")
	writeDoc(t, root, "docs/system/cli.md",
		"---\ntitle: \"CLI reference\"\nsubject: cli\npart_of: overview\nstatus: canonical\nlast_verified: \"2026-07-21 @ abc123\"\n---\n\n# CLI\n")
	writeDoc(t, root, ".tusker/specs/knowledge-graph.md",
		"---\ntitle: \"Knowledge graph\"\nsubject: knowledge-graph\npart_of: overview\nstatus: canonical\nupdates:\n  - docs/system/00-overview.md\nsources:\n  - docs/system/cli.md\n---\n\n# KG\n")
	writeDoc(t, root, ".tusker/specs/decisions/kg-grill.md",
		"---\ntitle: \"KG decisions\"\nsubject: kg-grill\npart_of: knowledge-graph\ndecides_for: knowledge-graph\nstatus: canonical\n---\n\n# Grill\n")
	return root
}

func TestMapRendersAllThreeArtifacts(t *testing.T) {
	root := wellFormedCorpus(t)
	if err := WriteDocsMap(root); err != nil {
		t.Fatalf("WriteDocsMap() error = %v", err)
	}

	overview, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(overviewRelPath)))
	if err != nil {
		t.Fatalf("read overview: %v", err)
	}
	overviewText := string(overview)
	if !strings.Contains(overviewText, docsMapBeginMarker) || !strings.Contains(overviewText, docsMapEndMarker) {
		t.Fatalf("overview missing generated region markers:\n%s", overviewText)
	}
	if !strings.Contains(overviewText, "```mermaid") || !strings.Contains(overviewText, "graph TD") {
		t.Fatalf("overview missing mermaid DAG:\n%s", overviewText)
	}
	if !strings.Contains(overviewText, "# Overview") {
		t.Fatalf("generation clobbered prose outside the fence:\n%s", overviewText)
	}
	for _, want := range []string{
		"n_cli -->|part of| n_overview",
		"n_knowledge_graph -->|updates| n_overview",
		"n_kg_grill -->|decides for| n_knowledge_graph",
	} {
		if !strings.Contains(overviewText, want) {
			t.Fatalf("mermaid DAG missing canonical edge %q:\n%s", want, overviewText)
		}
	}

	index, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(GeneratedIndexRelPath)))
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	indexText := string(index)
	for _, want := range []string{"# Documentation map", "## Top level", "| [cli](cli.md) |"} {
		if !strings.Contains(indexText, want) {
			t.Fatalf("index missing %q:\n%s", want, indexText)
		}
	}

	graphBytes, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(GeneratedGraphRelPath)))
	if err != nil {
		t.Fatalf("read graph: %v", err)
	}
	var graph mapGraph
	if err := json.Unmarshal(graphBytes, &graph); err != nil {
		t.Fatalf("graph.json is not valid JSON: %v", err)
	}
	if len(graph.Nodes) != 4 {
		t.Fatalf("expected 4 nodes, got %d", len(graph.Nodes))
	}
	var havePartOf, haveUpdates, haveDecidesFor, haveSource, haveCliPartOf bool
	for _, edge := range graph.Edges {
		switch edge.Kind {
		case "part_of":
			havePartOf = true
			if edge.From != "cli" || edge.To != "overview" {
				continue
			}
			haveCliPartOf = true
		case "updates":
			haveUpdates = true
		case "decides_for":
			haveDecidesFor = true
		case "source":
			if edge.From == "knowledge-graph" && edge.To == "cli" {
				haveSource = true
			}
		}
	}
	if !havePartOf || !haveCliPartOf || !haveUpdates || !haveDecidesFor || !haveSource {
		t.Fatalf("graph.json missing expected edge kinds: %#v", graph.Edges)
	}

	// The legacy docs/system mirror carries identical bytes until the
	// adoption story removes it; readers must prefer the generated location.
	for _, legacy := range []string{legacyIndexRelPath, legacyGraphRelPath} {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(legacy)))
		if err != nil {
			t.Fatalf("read legacy mirror %s: %v", legacy, err)
		}
		want := index
		if legacy == legacyGraphRelPath {
			want = graphBytes
		}
		if string(got) != string(want) {
			t.Fatalf("legacy mirror %s diverged from the generated location", legacy)
		}
	}

	// Re-running must be a no-op (deterministic output).
	before := map[string][]byte{overviewRelPath: overview, GeneratedIndexRelPath: index, GeneratedGraphRelPath: graphBytes}
	if err := WriteDocsMap(root); err != nil {
		t.Fatalf("second WriteDocsMap() error = %v", err)
	}
	for rel, want := range before {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("re-read %s: %v", rel, err)
		}
		if string(got) != string(want) {
			t.Fatalf("second run produced a diff in %s", rel)
		}
	}
}

func TestMapRefusesMalformedGraph(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, root string)
		code   string
	}{
		{
			name: "orphan",
			mutate: func(t *testing.T, root string) {
				writeDoc(t, root, "docs/system/orphan.md",
					"---\ntitle: \"Orphan\"\nsubject: orphan\nstatus: canonical\n---\n\n# Orphan\n")
			},
			code: "DOCS_MAP_ORPHAN",
		},
		{
			name: "duplicate",
			mutate: func(t *testing.T, root string) {
				writeDoc(t, root, "docs/system/cli-copy.md",
					"---\ntitle: \"CLI again\"\nsubject: cli\npart_of: overview\nstatus: canonical\n---\n\n# Dup\n")
			},
			code: "DOCS_MAP_DUPLICATE_SUBJECT",
		},
		{
			name: "dangling",
			mutate: func(t *testing.T, root string) {
				writeDoc(t, root, "docs/system/child.md",
					"---\ntitle: \"Child\"\nsubject: child\npart_of: nonexistent\nstatus: canonical\n---\n\n# Child\n")
			},
			code: "DOCS_MAP_DANGLING_EDGE",
		},
		{
			name: "cycle",
			mutate: func(t *testing.T, root string) {
				writeDoc(t, root, "docs/system/loop-a.md",
					"---\ntitle: \"A\"\nsubject: loop-a\npart_of: loop-b\nstatus: canonical\n---\n\n# A\n")
				writeDoc(t, root, "docs/system/loop-b.md",
					"---\ntitle: \"B\"\nsubject: loop-b\npart_of: loop-a\nstatus: canonical\n---\n\n# B\n")
			},
			code: "DOCS_MAP_CYCLE",
		},
		{
			name: "dangling updates",
			mutate: func(t *testing.T, root string) {
				writeDoc(t, root, ".tusker/specs/bad-updates.md",
					"---\ntitle: \"Bad updates\"\nsubject: bad-updates\npart_of: overview\nupdates: [missing-subject-or-file]\nstatus: canonical\n---\n\n# Bad updates\n")
			},
			code: "DOCS_MAP_DANGLING_UPDATES",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := wellFormedCorpus(t)
			tc.mutate(t, root)

			err := WriteDocsMap(root)
			if err == nil {
				t.Fatalf("expected refusal for %s", tc.name)
			}
			mapErr, ok := err.(*MapError)
			if !ok {
				t.Fatalf("expected *MapError, got %T: %v", err, err)
			}
			var found bool
			for _, defect := range mapErr.Defects {
				if defect.Code == tc.code {
					found = true
					if defect.Path == "" {
						t.Fatalf("defect %s does not name a file", tc.code)
					}
				}
			}
			if !found {
				t.Fatalf("expected defect %s, got %#v", tc.code, mapErr.Defects)
			}

			// A malformed graph writes no graph.json at either location;
			// the domain map does not depend on graph health and still
			// regenerates.
			for _, rel := range []string{GeneratedGraphRelPath, legacyGraphRelPath} {
				if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); !os.IsNotExist(err) {
					t.Fatalf("%s written despite refusal", rel)
				}
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(legacyIndexRelPath))); err != nil {
				t.Fatalf("domain map not written alongside a malformed graph: %v", err)
			}
		})
	}
}

func TestWriteDocsMapRejectsSymlinkedRootAndArtifactsBeforeWriting(t *testing.T) {
	root := wellFormedCorpus(t)
	symlinkRoot := filepath.Join(t.TempDir(), "repo-link")
	if err := os.Symlink(root, symlinkRoot); err != nil {
		t.Fatal(err)
	}
	if err := WriteDocsMap(symlinkRoot); err == nil || !strings.Contains(err.Error(), "real directory") {
		t.Fatalf("symlinked repository root accepted: %v", err)
	}

	external := filepath.Join(root, "outside.json")
	if err := os.WriteFile(external, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	graphPath := filepath.Join(root, filepath.FromSlash(GeneratedGraphRelPath))
	if err := os.MkdirAll(filepath.Dir(graphPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, graphPath); err != nil {
		t.Fatal(err)
	}
	overviewPath := filepath.Join(root, filepath.FromSlash(overviewRelPath))
	overviewBefore, err := os.ReadFile(overviewPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteDocsMap(root); err == nil || !strings.Contains(err.Error(), "symlinked") {
		t.Fatalf("symlinked graph target accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(GeneratedIndexRelPath))); !os.IsNotExist(err) {
		t.Fatalf("map wrote INDEX before rejecting symlink target: %v", err)
	}
	if overviewAfter, err := os.ReadFile(overviewPath); err != nil || string(overviewAfter) != string(overviewBefore) {
		t.Fatalf("map changed overview before rejecting symlink target: err=%v", err)
	}
	if target, err := os.Readlink(graphPath); err != nil || target != external {
		t.Fatalf("symlink target changed: target=%q err=%v", target, err)
	}
}
