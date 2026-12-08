package docgraph

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// LongDocumentLines is the length past which a document is reported long.
const LongDocumentLines = 1000

// LintReport is one documentation lint pass. Errors are the issues that fail
// the check; issues on baselined files are counted, not reported.
type LintReport struct {
	Config    Config  `json:"config"`
	Documents int     `json:"document_count"`
	Errors    []Issue `json:"errors"`
	// Violating lists every file with at least one error, baselined or not.
	Violating []string `json:"-"`
	// Baselined counts baselined files that still have errors, and
	// BaselinedIssues the errors they carry.
	Baselined       int `json:"baselined_files"`
	BaselinedIssues int `json:"baselined_issues"`
	// BaselineClean lists baseline entries that no longer violate; the
	// baseline can shrink by them.
	BaselineClean []string `json:"baseline_clean,omitempty"`
	Long          []string `json:"long"`
}

// Lint runs every documentation rule over the working tree. With only set it
// reports issues for those repository paths alone.
func Lint(repoRoot string, cfg Config, only []string) (LintReport, error) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return LintReport{}, err
	}
	files, err := worktreeFiles(root)
	if err != nil {
		return LintReport{}, err
	}
	baseline, _, err := ReadBaseline(root, cfg)
	if err != nil {
		return LintReport{}, err
	}
	return lintTree(root, cfg, files, func(rel string) bool { return pathExists(root, rel) }, baseline, only)
}

// worktreeFiles lists tracked and untracked, not ignored, files. Outside a
// git work tree it returns nil and the outside-home rule is skipped.
func worktreeFiles(root string) ([]string, error) {
	if !isGitRepo(root) {
		return nil, nil
	}
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, fmt.Errorf("list repository files: %w", err)
	}
	return splitNUL(string(out)), nil
}

func splitNUL(out string) []string {
	files := []string{}
	for _, path := range strings.Split(out, "\x00") {
		if path != "" {
			files = append(files, path)
		}
	}
	return files
}

// lintTree lints the documents under root. files lists the repository's files
// for the outside-home rule (nil skips it); exists answers whether a path
// named by a document exists; a baseline path exempts its issues only when its
// value is true (the path exists).
func lintTree(root string, cfg Config, files []string, exists func(string) bool, baseline map[string]bool, only []string) (LintReport, error) {
	header := validateHeader
	if cfg.Shaped() {
		header = func(doc Document) []Issue { return validateShapedHeader(doc, cfg) }
	}
	documents, issues, err := scanRepository(root, header)
	if err != nil {
		return LintReport{}, err
	}
	corpus := Corpus{Documents: documents}
	report := LintReport{Config: cfg, Documents: len(documents)}
	selected := map[string]bool{}
	for _, path := range only {
		selected[filepath.ToSlash(filepath.Clean(path))] = true
	}
	inScope := func(path string) bool {
		if only == nil || selected[path] {
			return true
		}
		for candidate := range selected {
			if strings.HasPrefix(candidate, path+"/") {
				return true
			}
		}
		return false
	}

	issues = append(issues, crossDocumentIssues(corpus)...)
	issues = append(issues, deadRefIssues(corpus, exists)...)
	if cfg.Shaped() {
		issues = append(issues, evidenceLinkIssues(corpus)...)
		rawIssues, err := rawFolderIssues(root, corpus, cfg)
		if err != nil {
			return LintReport{}, err
		}
		issues = append(issues, rawIssues...)
	}
	if cfg.Present {
		issues = append(issues, scratchLinkIssues(root, documents)...)
		issues = append(issues, outsideHomeIssues(root, cfg, files)...)
	}

	violating := map[string]bool{}
	baselined := map[string]bool{}
	for _, issue := range issues {
		if !inScope(issue.Path) {
			continue
		}
		violating[issue.Path] = true
		if baseline[issue.Path] {
			baselined[issue.Path] = true
			report.BaselinedIssues++
			continue
		}
		report.Errors = append(report.Errors, issue)
	}
	sortIssues(report.Errors)
	report.Baselined = len(baselined)
	for path := range violating {
		report.Violating = append(report.Violating, path)
	}
	sort.Strings(report.Violating)
	if only == nil {
		for path := range baseline {
			if !violating[path] {
				report.BaselineClean = append(report.BaselineClean, path)
			}
		}
		sort.Strings(report.BaselineClean)
	}
	for _, doc := range documents {
		if inScope(doc.Path) && strings.Count(doc.Body, "\n") > LongDocumentLines {
			report.Long = append(report.Long, doc.Path)
		}
	}
	return report, nil
}

// ValidateShapedCandidate checks one new document the way the shaped lint
// will once it is written: its own header against cfg, plus duplicate
// subjects and dangling links against the corpus it joins. Only issues on
// the candidate are returned, so unrelated corpus debt never blocks it.
func ValidateShapedCandidate(corpus Corpus, cfg Config, candidate Document) []Issue {
	issues := validateShapedHeader(candidate, cfg)
	if versionedFilename.MatchString(strings.TrimSuffix(filepath.Base(candidate.Path), filepath.Ext(candidate.Path))) {
		issues = append(issues, Issue{Code: "DOC_VERSIONED_FILENAME", Path: candidate.Path,
			Message: "version-suffixed document filename is forbidden; update the existing subject in place or supersede it under a new name"})
	}
	joined := Corpus{Documents: append(append([]Document{}, corpus.Documents...), candidate)}
	for _, issue := range crossDocumentIssues(joined) {
		if issue.Path == candidate.Path {
			issues = append(issues, issue)
		}
	}
	sortIssues(issues)
	return issues
}

var subjectToken = `(^|[^a-z0-9-])%s($|[^a-z0-9-])`

// validateShapedHeader applies the one-shape front matter contract: common
// fields, the kind's own fields, the closed domain and topic lists, and the
// subject-equals-file-name rule.
func validateShapedHeader(doc Document, cfg Config) []Issue {
	if IsForwardingStub(doc) {
		return nil
	}
	var issues []Issue
	add := func(code, format string, args ...any) {
		issues = append(issues, Issue{Code: code, Path: doc.Path, Message: fmt.Sprintf(format, args...)})
	}
	required := []string{"kind", "subject", "domain", "topics", "status", "read_when", "skip_when", "keywords"}
	switch doc.Kind {
	case KindDecision:
		required = append(required, "decided_by", "created")
	case KindEvidence:
		required = append(required, "question", "verdict", "date", "raw")
	}
	for _, key := range required {
		if value, declared := doc.Raw[key]; !declared || !headerPresent(value) {
			add("DOC_REQUIRED_FIELD_MISSING", "missing required header field %q for %s", key, doc.Kind)
		}
	}
	declared := strings.TrimSpace(scalar(doc.Raw["kind"]))
	if declared != "" {
		switch strings.ToLower(declared) {
		case string(KindDoc), string(KindDecision), string(KindProposal), string(KindEvidence):
		default:
			add("DOC_KIND_INVALID", "kind %q is not one of doc, decision, proposal, evidence", declared)
		}
	}
	if status := strings.ToLower(strings.TrimSpace(doc.Status)); status != "" && !containsFold(LifecycleValues(doc.Kind), status) {
		add("DOC_LIFECYCLE_INVALID", "status %q is not valid for %s; use %s", doc.Status, doc.Kind, strings.Join(LifecycleValues(doc.Kind), "|"))
	}
	if code, message := checkConformance(doc); code != "" {
		add(code, "%s", message)
	}
	folder := DocumentDomain(doc.Path)
	if domain := scalar(doc.Raw["domain"]); domain != "" {
		switch {
		case !containsFold(cfg.Domains, domain):
			add("DOC_DOMAIN_INVALID", "domain %q is not in the configured list (%s)", domain, strings.Join(cfg.Domains, ", "))
		case domain != folder:
			add("DOC_DOMAIN_INVALID", "domain %q does not match the folder; move the file to %s/%s/ or fix the field", domain, DocsSystemRoot, domain)
		}
	} else if folder == "" {
		add("DOC_DOMAIN_INVALID", "document sits directly in %s; move it into a domain folder", DocsSystemRoot)
	}
	topics := Topics(doc)
	if _, declared := doc.Raw["topics"]; declared && (len(topics) == 0 || len(topics) > 3) {
		add("DOC_TOPICS_INVALID", "%d topics; use one to three", len(topics))
	}
	for _, topic := range topics {
		if !containsFold(cfg.Topics, topic) {
			add("DOC_TOPICS_INVALID", "topic %q is not in the closed list (%s)", topic, strings.Join(cfg.Topics, ", "))
		}
	}
	if subject := strings.TrimSpace(doc.Subject); subject != "" {
		if want := expectedSubject(doc.Path); subject != want {
			add("DOC_SUBJECT_FILENAME", "subject %q must equal the file name slug %q", subject, want)
		}
	}
	return issues
}

// expectedSubject is the file name slug; a domain's findings.md is named
// <domain>-findings so subjects stay unique across domains.
func expectedSubject(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if name == "findings" {
		if domain := DocumentDomain(path); domain != "" {
			return domain + "-findings"
		}
	}
	return name
}

// isFindingsPage reports whether a document is its domain's findings page.
func isFindingsPage(doc Document) bool {
	return filepath.Base(doc.Path) == "findings.md" && DocumentDomain(doc.Path) != ""
}

// evidenceLinkIssues requires every final evidence document to be named on
// its domain's findings page.
func evidenceLinkIssues(corpus Corpus) []Issue {
	findings := map[string]Document{}
	for _, doc := range corpus.Documents {
		if isFindingsPage(doc) {
			findings[DocumentDomain(doc.Path)] = doc
		}
	}
	var issues []Issue
	for _, doc := range corpus.Documents {
		if doc.Kind != KindEvidence || !strings.EqualFold(strings.TrimSpace(doc.Status), "final") || doc.Subject == "" {
			continue
		}
		domain := DeclaredDomain(doc)
		page, ok := findings[domain]
		if !ok {
			issues = append(issues, Issue{Code: "DOC_EVIDENCE_UNLINKED", Path: doc.Path,
				Message: fmt.Sprintf("final evidence needs a row on its domain's findings page, but %s/%s/findings.md does not exist", DocsSystemRoot, domain)})
			continue
		}
		pattern := regexp.MustCompile(fmt.Sprintf(subjectToken, regexp.QuoteMeta(strings.ToLower(doc.Subject))))
		if !pattern.MatchString(strings.ToLower(page.Body)) {
			issues = append(issues, Issue{Code: "DOC_EVIDENCE_UNLINKED", Path: doc.Path,
				Message: fmt.Sprintf("final evidence %q is not linked from %s; add its findings row", doc.Subject, page.Path)})
		}
	}
	return issues
}

// rawFolderIssues reports evidence raw folders no evidence document names and
// folders over the inline size limit.
func rawFolderIssues(root string, corpus Corpus, cfg Config) ([]Issue, error) {
	var named []string
	for _, doc := range corpus.Documents {
		if doc.Kind != KindEvidence {
			continue
		}
		for _, entry := range list(doc.Raw["raw"]) {
			named = append(named, strings.Trim(filepath.ToSlash(filepath.Clean(entry)), "/"))
		}
	}
	var folders []string
	for _, pattern := range []string{DocsSystemRoot + "/*/evidence/*", DocsSystemRoot + "/domains/*/evidence/*"} {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(pattern)))
		if err != nil {
			return nil, err
		}
		for _, match := range matches {
			if info, err := os.Lstat(match); err == nil && info.IsDir() {
				rel, _ := filepath.Rel(root, match)
				if folder, ok := rawFolderOf(filepath.ToSlash(rel) + "/x"); ok {
					folders = append(folders, folder)
				}
			}
		}
	}
	sort.Strings(folders)
	var issues []Issue
	for _, folder := range folders {
		isNamed := false
		for _, entry := range named {
			if entry == folder || strings.HasPrefix(entry, folder+"/") {
				isNamed = true
				break
			}
		}
		if !isNamed {
			issues = append(issues, Issue{Code: "DOC_RAW_ORPHAN", Path: folder, Message: "raw data folder is not named in any evidence document's raw field"})
		}
		var size int64
		_ = filepath.WalkDir(filepath.Join(root, filepath.FromSlash(folder)), func(_ string, entry fs.DirEntry, err error) error {
			if err == nil && entry.Type().IsRegular() {
				if info, infoErr := entry.Info(); infoErr == nil {
					size += info.Size()
				}
			}
			return nil
		})
		if limit := int64(cfg.RawInlineLimitMB) << 20; cfg.RawInlineLimitMB > 0 && size > limit {
			issues = append(issues, Issue{Code: "DOC_RAW_TOO_LARGE", Path: folder,
				Message: fmt.Sprintf("raw data is %.1f MB, over the %d MB inline limit; move it to object storage and put the key in raw", float64(size)/(1<<20), cfg.RawInlineLimitMB)})
		}
	}
	return issues, nil
}

const scratchPathMarker = ".tusker/scratch/"

// scratchPathPattern matches a concrete scratch path such as
// .tusker/scratch/IDX-T-0011/run.log. Placeholders (.tusker/scratch/<TASK-ID>/)
// and the bare folder name describe the rule itself and are not links.
var scratchPathPattern = regexp.MustCompile(`\.tusker/scratch/[A-Za-z0-9_][^\s` + "`" + `)\]"'<>,;]*`)

// scratchLinkIssues reports documents (front matter included) that name a
// concrete .tusker/scratch/ path: gc deletes scratch, so the reference will dangle.
func scratchLinkIssues(root string, documents []Document) []Issue {
	var issues []Issue
	for _, doc := range documents {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(doc.Path)))
		if err != nil {
			continue
		}
		match := scratchPathPattern.Find(content)
		if match == nil {
			continue
		}
		issues = append(issues, Issue{Code: "DOC_SCRATCH_LINK", Path: doc.Path,
			Message: "names " + string(match) + "; scratch is disposable, so move the artifact into an evidence doc's raw folder or object storage and link that"})
	}
	return issues
}

// outsideHomeIssues reports Markdown files outside the docs home that the
// allow list does not cover. Tracker files under .tusker/ are exempt except
// the legacy specs and knowledge roots. Without a file list (not a git work
// tree) the rule is skipped.
func outsideHomeIssues(root string, cfg Config, files []string) []Issue {
	seen := map[string]bool{}
	var issues []Issue
	for _, path := range files {
		path = filepath.ToSlash(filepath.Clean(path))
		if seen[path] || !strings.EqualFold(filepath.Ext(path), ".md") || !outsideHome(path, cfg) {
			continue
		}
		seen[path] = true
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(path))); err != nil {
			continue
		}
		issues = append(issues, Issue{Code: "DOC_OUTSIDE_HOME", Path: path,
			Message: fmt.Sprintf("Markdown outside %s; move it to %s/<domain>/ with front matter, or add it to allow_outside_home in %s", cfg.Home, cfg.Home, DocsConfigRelPath)})
	}
	return issues
}

func outsideHome(path string, cfg Config) bool {
	if strings.HasPrefix(path, cfg.Home+"/") {
		return false
	}
	if strings.HasPrefix(path, ".tusker/") && !strings.HasPrefix(path, SpecsRoot+"/") && !strings.HasPrefix(path, ".tusker/knowledge/") {
		return false
	}
	for _, pattern := range cfg.AllowOutsideHome {
		if matchGlob(strings.TrimPrefix(filepath.ToSlash(pattern), "./"), path) {
			return false
		}
	}
	return true
}

// BaselinePath returns the absolute baseline file path.
func BaselinePath(root string, cfg Config) string {
	return filepath.Join(root, filepath.FromSlash(cfg.Baseline))
}

// ReadBaseline returns the baselined paths, each mapped to whether it still
// exists under root. Only existing paths are exempt, so a new file created at
// a deleted path's location does not inherit its exemption. Without a config
// file there is no baseline.
func ReadBaseline(root string, cfg Config) (map[string]bool, bool, error) {
	set := map[string]bool{}
	if !cfg.Present {
		return set, false, nil
	}
	file, err := os.Open(BaselinePath(root, cfg))
	if errors.Is(err, os.ErrNotExist) {
		return set, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line != "" && !strings.HasPrefix(line, "#") {
			path := filepath.ToSlash(filepath.Clean(line))
			_, statErr := os.Lstat(filepath.Join(root, filepath.FromSlash(path)))
			set[path] = statErr == nil
		}
	}
	return set, true, scanner.Err()
}

// WriteBaseline writes the sorted baseline. create refuses an existing file;
// otherwise the file must exist and the new set may not add a path to it.
// Paths are the violating files, so entries for deleted paths drop out.
func WriteBaseline(root string, cfg Config, paths []string, create bool) error {
	if !cfg.Present {
		return fmt.Errorf("no %s: a baseline needs a project docs config", DocsConfigRelPath)
	}
	current, exists, err := ReadBaseline(root, cfg)
	if err != nil {
		return err
	}
	switch {
	case create && exists:
		return fmt.Errorf("baseline %s already exists; use --update-baseline to shrink it", cfg.Baseline)
	case !create && !exists:
		return fmt.Errorf("baseline %s does not exist; create it once with --init-baseline", cfg.Baseline)
	}
	if !create {
		var added []string
		for _, path := range paths {
			if _, listed := current[path]; !listed {
				added = append(added, path)
			}
		}
		if len(added) > 0 {
			shown := added
			if len(shown) > 10 {
				shown = shown[:10]
			}
			return fmt.Errorf("the baseline may only shrink, but %d file(s) would be added (fix them instead): %s", len(added), strings.Join(shown, ", "))
		}
	}
	sorted := append([]string(nil), paths...)
	sort.Strings(sorted)
	var builder strings.Builder
	builder.WriteString("# Markdown files that predate the docs shape. Generated by tusker check --only docs; may only shrink.\n")
	for _, path := range sorted {
		builder.WriteString(path + "\n")
	}
	target := BaselinePath(root, cfg)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, []byte(builder.String()), 0o644)
}

// headerPresent reports whether a front matter value is set: a non-empty
// scalar (dates included) or a list. An empty list is a declared answer
// (`raw: []` means the evidence has no raw data); topics count separately.
func headerPresent(value any) bool {
	switch value.(type) {
	case nil:
		return false
	case []any, []string:
		return true
	default:
		return scalar(value) != ""
	}
}

func containsFold(values []string, want string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(want)) {
			return true
		}
	}
	return false
}
