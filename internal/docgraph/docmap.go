package docgraph

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	docsMapBeginMarker = "<!-- tusker:docs-map:begin -->"
	docsMapEndMarker   = "<!-- tusker:docs-map:end -->"

	overviewRelPath = "docs/system/00-overview.md"

	// Portable generated locations (S46). The generated graph lives under
	// .tusker with the other generated caches; the docs map lives in
	// docs/system. A plain overview remains useful with these outputs absent.
	GeneratedDocsRoot     = ".tusker/_generated/docs"
	GeneratedGraphRelPath = ".tusker/_generated/docs/graph.json"
	// IndexRelPath is the top-level docs map.
	IndexRelPath       = "docs/system/INDEX.md"
	legacyGraphRelPath = "docs/system/graph.json"
)

// MapDefect names one structural reason the doc graph cannot be turned into a
// map. Generation refuses the whole corpus when any defect is present.
type MapDefect struct {
	Code    string
	Path    string
	Message string
}

// MapError is returned when the corpus is malformed. It carries every defect so
// a caller can report all of them at once; nothing is written when it is set.
type MapError struct {
	Defects []MapDefect
}

func (e *MapError) Error() string {
	if e == nil || len(e.Defects) == 0 {
		return "doc graph is malformed"
	}
	parts := make([]string, 0, len(e.Defects))
	for _, defect := range e.Defects {
		parts = append(parts, fmt.Sprintf("%s: %s (%s)", defect.Code, defect.Message, defect.Path))
	}
	return "doc graph is malformed: " + strings.Join(parts, "; ")
}

type mapNode struct {
	Subject string `json:"subject"`
	Kind    Kind   `json:"kind"`
	Path    string `json:"path"`
	Title   string `json:"title"`
	Status  string `json:"status"`
}

type mapEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

type mapGraph struct {
	Nodes []mapNode `json:"nodes"`
	Edges []mapEdge `json:"edges"`
}

type mapArtifacts struct {
	overview string
	graph    []byte
	// maps holds the top-level map (docs/system/INDEX.md) and the per-domain
	// indexes, keyed by repository path.
	maps map[string]string
}

// WriteDocsMap regenerates the doc-map artifacts on disk from the current
// front-matter corpus. It refuses malformed graphs and writes nothing in that
// case. Output is deterministic (sorted by subject) so re-running is a no-op.
//
// The graph is written to its portable generated location
// (.tusker/_generated/docs) and mirrored to docs/system/graph.json. Generated
// domain indexes the map no longer writes are deleted.
func WriteDocsMap(repoRoot string) error {
	artifacts, buildErr := buildDocsMap(repoRoot)
	mapErr, malformed := buildErr.(*MapError)
	if buildErr != nil && !malformed {
		return buildErr
	}
	root, err := openDocsMapRoot(repoRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	type write struct {
		rel  string
		data []byte
	}
	var writes []write
	for _, rel := range sortedKeys(artifacts.maps) {
		writes = append(writes, write{rel, []byte(artifacts.maps[rel])})
	}
	if !malformed {
		writes = append(writes, write{GeneratedGraphRelPath, artifacts.graph}, write{legacyGraphRelPath, artifacts.graph})
		if artifacts.overview != "" {
			writes = append(writes, write{overviewRelPath, []byte(artifacts.overview)})
		}
	}
	for _, current := range writes {
		if err := validateDocsMapArtifact(root, current.rel); err != nil {
			return err
		}
	}
	for _, current := range writes {
		if err := root.MkdirAll(filepath.Dir(filepath.FromSlash(current.rel)), 0o755); err != nil {
			return err
		}
		if err := writeDocsMapArtifact(root, current.rel, current.data); err != nil {
			return err
		}
	}
	stale, err := staleDomainMaps(repoRoot, artifacts.maps)
	if err != nil {
		return err
	}
	for _, rel := range stale {
		if err := root.Remove(filepath.FromSlash(rel)); err != nil {
			return err
		}
	}
	if malformed {
		return mapErr
	}
	return nil
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func openDocsMapRoot(repoRoot string) (*os.Root, error) {
	abs, err := filepath.Abs(filepath.Clean(strings.TrimSpace(repoRoot)))
	if err != nil || strings.TrimSpace(repoRoot) == "" {
		return nil, fmt.Errorf("documentation map repository root is unavailable")
	}
	before, err := os.Lstat(abs)
	if err != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("documentation map repository root must be a real directory: %s", abs)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("canonicalize documentation map repository root: %w", err)
	}
	resolved, err = filepath.Abs(filepath.Clean(resolved))
	if err != nil {
		return nil, fmt.Errorf("canonicalize documentation map repository root: %w", err)
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, fmt.Errorf("open documentation map repository root: %w", err)
	}
	opened, openErr := root.Stat(".")
	after, statErr := os.Lstat(resolved)
	if openErr != nil || statErr != nil || !os.SameFile(before, after) || !os.SameFile(opened, after) {
		_ = root.Close()
		return nil, fmt.Errorf("documentation map repository root changed while opening")
	}
	return root, nil
}

func writeDocsMapArtifact(root *os.Root, relative string, data []byte) error {
	if err := validateDocsMapArtifact(root, relative); err != nil {
		return err
	}
	clean := filepath.Clean(filepath.FromSlash(relative))
	// Open without O_TRUNC: a concurrent symlink swap must be rejected before
	// any existing target bytes are destroyed.
	file, err := root.OpenFile(clean, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	opened, statErr := file.Stat()
	if statErr != nil || !opened.Mode().IsRegular() {
		_ = file.Close()
		return fmt.Errorf("documentation map artifact changed while opening: %s", relative)
	}
	after, statErr := root.Lstat(clean)
	if statErr != nil || after.Mode()&os.ModeSymlink != 0 || !after.Mode().IsRegular() || !os.SameFile(opened, after) {
		_ = file.Close()
		return fmt.Errorf("documentation map artifact changed while opening: %s", relative)
	}
	if err := file.Truncate(0); err != nil {
		_ = file.Close()
		return err
	}
	written, writeErr := file.Write(data)
	if writeErr == nil && written != len(data) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	pathAfter, pathErr := root.Lstat(clean)
	if writeErr == nil && (pathErr != nil || pathAfter.Mode()&os.ModeSymlink != 0 || !pathAfter.Mode().IsRegular() || !os.SameFile(opened, pathAfter)) {
		writeErr = fmt.Errorf("documentation map artifact changed while writing: %s", relative)
	}
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func validateDocsMapArtifact(root *os.Root, relative string) error {
	clean := filepath.Clean(filepath.FromSlash(relative))
	if filepath.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return fmt.Errorf("documentation map artifact escapes repository: %s", relative)
	}
	if err := rejectDocsMapSymlinkPath(root, clean); err != nil {
		return err
	}
	before, statErr := root.Lstat(clean)
	if statErr != nil && !os.IsNotExist(statErr) {
		return statErr
	}
	if statErr == nil && (!before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("documentation map artifact is not a regular file: %s", relative)
	}
	return nil
}

func rejectDocsMapSymlinkPath(root *os.Root, relative string) error {
	current := "."
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		if part == "." || part == "" {
			continue
		}
		if current == "." {
			current = part
		} else {
			current = filepath.Join(current, part)
		}
		info, err := root.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("documentation map artifact path is symlinked: %s", relative)
		}
	}
	return nil
}

// CheckDocsMapFresh regenerates the artifacts in memory and diffs them against
// the committed files. Stale or missing artifacts, and malformed graphs, are
// returned as named issues pointing back at the map command.
//
// Freshness is judged at the portable generated location. When the generated
// outputs exist only at the legacy docs/system paths, freshness reports a
// DOCS_MAP_LEGACY_LOCATION migration diagnostic instead of stale/missing
// errors so the move stays explicit and recoverable.
func CheckDocsMapFresh(repoRoot string) ([]Issue, error) {
	_, statErr := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(overviewRelPath)))
	hasOverview := !os.IsNotExist(statErr)
	if !hasOverview {
		// Without an overview only a domain-configured repository has a map.
		if cfg, err := LoadConfig(repoRoot); err != nil || !cfg.Shaped() {
			return nil, err
		}
	}
	artifacts, err := buildDocsMap(repoRoot)
	mapErr, malformed := err.(*MapError)
	if err != nil && !malformed {
		return nil, err
	}
	var issues []Issue
	if malformed {
		for _, defect := range mapErr.Defects {
			issues = append(issues, Issue{Code: defect.Code, Path: defect.Path, Message: defect.Message})
		}
	}
	mapStale, err := MapIssues(repoRoot, artifacts.maps)
	if err != nil {
		return nil, err
	}
	issues = append(issues, mapStale...)
	if malformed {
		sortIssues(issues)
		return issues, nil
	}
	committed, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(overviewRelPath)))
	if err != nil && hasOverview {
		return nil, err
	}
	if hasOverview && !bytes.Equal(committed, []byte(artifacts.overview)) {
		issues = append(issues, Issue{
			Code:    "DOCS_MAP_STALE",
			Path:    overviewRelPath,
			Message: "generated doc map is stale; run `tusker check --fix`",
		})
	}
	graph, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(GeneratedGraphRelPath)))
	switch {
	case err != nil && !os.IsNotExist(err):
		return nil, err
	case err != nil:
		if legacy, legacyErr := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(legacyGraphRelPath))); legacyErr == nil && bytes.Equal(legacy, artifacts.graph) {
			issues = append(issues, Issue{Code: "DOCS_MAP_LEGACY_LOCATION", Path: GeneratedGraphRelPath,
				Message: "generated doc map lives only at the legacy " + legacyGraphRelPath + " path; run `tusker check --fix` to move it to " + GeneratedGraphRelPath})
		} else {
			issues = append(issues, Issue{Code: "DOCS_MAP_STALE", Path: GeneratedGraphRelPath, Message: "generated doc map is missing; run `tusker check --fix`"})
		}
	case !bytes.Equal(graph, artifacts.graph):
		issues = append(issues, Issue{Code: "DOCS_MAP_STALE", Path: GeneratedGraphRelPath, Message: "generated doc map is stale; run `tusker check --fix`"})
	}
	sortIssues(issues)
	return issues, nil
}

// buildDocsMap renders every map artifact. The domain maps never depend on
// graph health: when the graph is malformed it returns them with a *MapError
// and leaves the overview diagram and graph empty.
func buildDocsMap(repoRoot string) (mapArtifacts, error) {
	corpus, _, err := LoadRepository(repoRoot)
	if err != nil {
		return mapArtifacts{}, err
	}
	cfg, err := LoadConfig(repoRoot)
	if err != nil {
		return mapArtifacts{}, err
	}
	docs := make([]Document, len(corpus.Documents))
	copy(docs, corpus.Documents)
	sort.Slice(docs, func(i, j int) bool { return docs[i].Subject < docs[j].Subject })

	artifacts := mapArtifacts{maps: renderDomainMaps(docs, cfg)}
	if defects := findMapDefects(repoRoot, docs, cfg); len(defects) > 0 {
		sort.Slice(defects, func(i, j int) bool {
			if defects[i].Path != defects[j].Path {
				return defects[i].Path < defects[j].Path
			}
			return defects[i].Code < defects[j].Code
		})
		return artifacts, &MapError{Defects: defects}
	}

	// The overview diagram is optional: a repository filed by domain may
	// have no 00-overview.md.
	overviewPath := filepath.Join(repoRoot, filepath.FromSlash(overviewRelPath))
	if current, err := os.ReadFile(overviewPath); err == nil {
		if artifacts.overview, err = injectRegion(string(current), renderMermaid(docs)); err != nil {
			return mapArtifacts{}, err
		}
	} else if !os.IsNotExist(err) {
		return mapArtifacts{}, err
	}
	if artifacts.graph, err = renderGraphJSON(docs); err != nil {
		return mapArtifacts{}, err
	}
	return artifacts, nil
}

// MapFiles lists the domain map files `tusker docs map` writes, with their
// rendered content, without writing anything.
func MapFiles(repoRoot string) (map[string]string, error) {
	artifacts, err := buildDocsMap(repoRoot)
	if _, malformed := err.(*MapError); err != nil && !malformed {
		return nil, err
	}
	return artifacts.maps, nil
}

// MapIssues compares the rendered docs map files with the files under root:
// a missing or different map, or a generated domain index the map no longer
// writes, is DOCS_MAP_STALE.
func MapIssues(root string, maps map[string]string) ([]Issue, error) {
	var issues []Issue
	for _, rel := range sortedKeys(maps) {
		current, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err != nil || !bytes.Equal(current, []byte(maps[rel])) {
			issues = append(issues, Issue{Code: "DOCS_MAP_STALE", Path: rel, Message: "generated docs map is stale or missing; run `tusker docs map`"})
		}
	}
	stale, err := staleDomainMaps(root, maps)
	if err != nil {
		return nil, err
	}
	for _, rel := range stale {
		issues = append(issues, Issue{Code: "DOCS_MAP_STALE", Path: rel, Message: "generated index for a domain the map no longer lists; run `tusker docs map` to delete it"})
	}
	return issues, nil
}

// staleDomainMaps lists generated docs/system/<folder>/INDEX.md files that
// are not part of the rendered map.
func staleDomainMaps(root string, maps map[string]string) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(DocsSystemRoot), "*", "INDEX.md"))
	if err != nil {
		return nil, err
	}
	var stale []string
	for _, match := range matches {
		rel := DocsSystemRoot + "/" + filepath.Base(filepath.Dir(match)) + "/INDEX.md"
		if _, written := maps[rel]; !written && isGeneratedMap(match) {
			stale = append(stale, rel)
		}
	}
	sort.Strings(stale)
	return stale, nil
}

func findMapDefects(repoRoot string, docs []Document, cfg Config) []MapDefect {
	var defects []MapDefect
	subjects := make(map[string]struct{}, len(docs))
	seen := make(map[string]struct{}, len(docs))
	for _, doc := range docs {
		if doc.Subject == "" {
			continue
		}
		if _, ok := seen[doc.Subject]; ok {
			defects = append(defects, MapDefect{
				Code:    "DOCS_MAP_DUPLICATE_SUBJECT",
				Path:    doc.Path,
				Message: fmt.Sprintf("duplicate subject %q cannot appear on the map", doc.Subject),
			})
			continue
		}
		seen[doc.Subject] = struct{}{}
		subjects[doc.Subject] = struct{}{}
	}

	for _, doc := range docs {
		for _, target := range doc.Updates {
			target = strings.TrimSpace(target)
			if target == "" {
				continue
			}
			if _, ok := subjects[target]; ok || repoFileExists(repoRoot, target) {
				continue
			}
			defects = append(defects, MapDefect{
				Code:    "DOCS_MAP_DANGLING_UPDATES",
				Path:    doc.Path,
				Message: fmt.Sprintf("updates names %q, but it is neither a document subject nor an existing repository path", target),
			})
		}
	}

	for _, doc := range docs {
		if isRoot(doc) {
			continue
		}
		parent := strings.TrimSpace(doc.PartOf)
		if parent == "" && cfg.Shaped() {
			// The one-shape contract files documents by domain, not part_of.
			continue
		}
		if parent == "" {
			defects = append(defects, MapDefect{
				Code:    "DOCS_MAP_ORPHAN",
				Path:    doc.Path,
				Message: fmt.Sprintf("document %q has no part_of parent and is not the root overview", doc.Subject),
			})
			continue
		}
		if _, ok := subjects[parent]; !ok {
			defects = append(defects, MapDefect{
				Code:    "DOCS_MAP_DANGLING_EDGE",
				Path:    doc.Path,
				Message: fmt.Sprintf("part_of names %q, but no document declares that subject", parent),
			})
		}
	}

	for _, doc := range docs {
		successor := strings.TrimSpace(doc.SupersededBy)
		if successor == "" {
			continue
		}
		if _, ok := subjects[successor]; !ok {
			defects = append(defects, MapDefect{
				Code:    "DOCS_MAP_DANGLING_EDGE",
				Path:    doc.Path,
				Message: fmt.Sprintf("superseded_by names %q, but no document declares that subject", successor),
			})
		}
	}

	defects = append(defects, findPartOfCycles(docs, subjects)...)
	_, broken := SemanticLinks(Corpus{Documents: docs})
	for _, link := range broken {
		// These metadata fields retain the older, more actionable defect code
		// above. Keep the shared resolver as the decision point without
		// reporting those same missing routes a second time.
		if link.Kind == "part_of" || link.Kind == "updates" || link.Kind == "superseded_by" {
			continue
		}
		defects = append(defects, MapDefect{
			Code:    "DOCS_MAP_DANGLING_LINK",
			Path:    link.Path,
			Message: fmt.Sprintf("%s reference %q does not resolve to a managed document", link.Kind, link.Ref),
		})
	}
	return defects
}

func findPartOfCycles(docs []Document, subjects map[string]struct{}) []MapDefect {
	parent := make(map[string]string, len(docs))
	pathBySubject := make(map[string]string, len(docs))
	for _, doc := range docs {
		if doc.Subject == "" {
			continue
		}
		pathBySubject[doc.Subject] = doc.Path
		if target := strings.TrimSpace(doc.PartOf); target != "" {
			if _, ok := subjects[target]; ok {
				parent[doc.Subject] = target
			}
		}
	}

	const (
		visiting = 1
		done     = 2
	)
	state := make(map[string]int, len(parent))
	reported := make(map[string]struct{})
	var defects []MapDefect

	var walk func(subject string, stack []string)
	walk = func(subject string, stack []string) {
		switch state[subject] {
		case done:
			return
		case visiting:
			cycle := append(stack, subject)
			for _, member := range cycleMembers(cycle, subject) {
				if _, ok := reported[member]; ok {
					continue
				}
				reported[member] = struct{}{}
				defects = append(defects, MapDefect{
					Code:    "DOCS_MAP_CYCLE",
					Path:    pathBySubject[member],
					Message: fmt.Sprintf("part_of chain forms a cycle through %q", member),
				})
			}
			return
		}
		state[subject] = visiting
		if next, ok := parent[subject]; ok {
			walk(next, append(stack, subject))
		}
		state[subject] = done
	}

	starts := make([]string, 0, len(parent))
	for subject := range parent {
		starts = append(starts, subject)
	}
	sort.Strings(starts)
	for _, subject := range starts {
		walk(subject, nil)
	}
	return defects
}

func cycleMembers(stack []string, start string) []string {
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == start {
			return stack[i:]
		}
	}
	return stack
}

func renderMermaid(docs []Document) string {
	ids := make(map[string]string, len(docs))
	for _, doc := range docs {
		if doc.Subject != "" {
			ids[doc.Subject] = mermaidID(doc.Subject)
		}
	}

	var builder strings.Builder
	builder.WriteString("```mermaid\ngraph TD\n")
	for _, doc := range docs {
		if doc.Subject == "" {
			continue
		}
		builder.WriteString(fmt.Sprintf("  %s[%q]\n", ids[doc.Subject], mermaidLabel(doc)))
	}
	links, _ := SemanticLinks(Corpus{Documents: docs})
	for _, link := range links {
		fromID, fromOK := ids[link.From]
		toID, toOK := ids[link.To]
		if !fromOK || !toOK {
			continue
		}
		builder.WriteString(fmt.Sprintf("  %s -->|%s| %s\n", fromID, mermaidEdgeLabel(link.Kind), toID))
	}
	builder.WriteString("```")
	return builder.String()
}

func mermaidEdgeLabel(kind string) string {
	switch kind {
	case "part_of":
		return "part of"
	case "updates":
		return "updates"
	case "decides_for":
		return "decides for"
	case "superseded_by":
		return "superseded by"
	case "source":
		return "source"
	case "link":
		return "link"
	default:
		return kind
	}
}

func mermaidLabel(doc Document) string {
	title := scalar(doc.Raw["title"])
	if title == "" {
		title = doc.Subject
	}
	return title
}

func mermaidID(subject string) string {
	var builder strings.Builder
	for _, r := range subject {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			builder.WriteRune(r)
		default:
			builder.WriteByte('_')
		}
	}
	id := builder.String()
	if id == "" {
		return "node"
	}
	return "n_" + id
}

func repoFileExists(repoRoot, target string) bool {
	if filepath.IsAbs(target) {
		return false
	}
	candidate := filepath.Join(repoRoot, filepath.FromSlash(target))
	rel, err := filepath.Rel(repoRoot, candidate)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	info, err := os.Stat(candidate)
	return err == nil && !info.IsDir()
}

func renderGraphJSON(docs []Document) ([]byte, error) {
	graph := mapGraph{Nodes: []mapNode{}, Edges: []mapEdge{}}
	for _, doc := range docs {
		if doc.Subject == "" {
			continue
		}
		graph.Nodes = append(graph.Nodes, mapNode{
			Subject: doc.Subject,
			Kind:    doc.Kind,
			Path:    doc.Path,
			Title:   scalar(doc.Raw["title"]),
			Status:  doc.Status,
		})
	}
	links, _ := SemanticLinks(Corpus{Documents: docs})
	for _, link := range links {
		graph.Edges = append(graph.Edges, mapEdge{From: link.From, To: link.To, Kind: link.Kind})
	}
	sort.SliceStable(graph.Edges, func(i, j int) bool {
		if graph.Edges[i].From != graph.Edges[j].From {
			return graph.Edges[i].From < graph.Edges[j].From
		}
		if graph.Edges[i].Kind != graph.Edges[j].Kind {
			return graph.Edges[i].Kind < graph.Edges[j].Kind
		}
		return graph.Edges[i].To < graph.Edges[j].To
	})
	encoded, err := json.MarshalIndent(graph, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func injectRegion(content, body string) (string, error) {
	region := docsMapBeginMarker + "\n" + body + "\n" + docsMapEndMarker
	begin := strings.Index(content, docsMapBeginMarker)
	end := strings.Index(content, docsMapEndMarker)
	if begin < 0 && end < 0 {
		trimmed := strings.TrimRight(content, "\n")
		return trimmed + "\n\n" + region + "\n", nil
	}
	if begin < 0 || end < 0 || end < begin {
		return "", fmt.Errorf("%s: malformed generated region markers", overviewRelPath)
	}
	after := end + len(docsMapEndMarker)
	return content[:begin] + region + content[after:], nil
}
