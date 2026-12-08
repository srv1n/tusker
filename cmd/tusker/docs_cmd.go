package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"tusker/internal/docgraph"
)

// docsCmd dispatches the docs subcommands through a table so new subcommands
// (map is wired at integration) slot in without touching the caller, and an
// unknown subcommand fails cleanly rather than falling through.
func docsCmd(subcommand string, args Args) error {
	handlers := map[string]func(Args) error{
		"find":      docsFindCmd,
		"new":       docsNewCmd,
		"map":       docsMapCmd,
		"tree":      docsTreeCmd,
		"status":    docsStatusCmd,
		"verify":    docsVerifyCmd,
		"adopt":     docsAdoptCmd,
		"browse":    docsBrowseCmd,
		"read":      docsReadCmd,
		"backlinks": docsBacklinksCmd,
		"check":     docsCheckCmd,
		"touch":     docsTouchCmd,
	}
	handler, ok := handlers[subcommand]
	if !ok {
		return tuskerError(errorInvalidArg, "unknown docs subcommand: "+subcommand)
	}
	return handler(args)
}

func docsStatusCmd(args Args) error {
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	if args.Bool("unbuilt") {
		return docsUnbuiltCmd(vaultPath)
	}
	result, err := docgraph.DocsFreshness(v7RepoRoot(vaultPath))
	if err != nil {
		return err
	}
	gaps, err := docgraph.DocsCoverageGaps(v7RepoRoot(vaultPath))
	if err != nil {
		return err
	}
	staleOnly := args.Bool("stale")
	staleCount := 0
	filtered := result[:0]
	for _, item := range result {
		if item.Stale {
			staleCount++
		}
		if !staleOnly || item.Stale {
			filtered = append(filtered, item)
		}
	}
	result = filtered
	if args.Bool("json") {
		rows := make([]map[string]any, 0, len(result))
		for _, item := range result {
			rows = append(rows, map[string]any{
				"subject": item.Document.Subject, "path": item.Document.Path,
				"last_verified": item.Document.LastVerified, "touching_commits": item.TouchingCommits,
				"never_verified": item.NeverVerified, "stale": item.Stale,
			})
		}
		emitJSON(map[string]any{"documents": rows, "coverage_gaps": gaps})
	} else {
		for _, item := range result {
			lastVerified := strings.TrimSpace(item.Document.LastVerified)
			freshness := fmt.Sprintf("%d commits since %s", item.TouchingCommits, lastVerified)
			switch {
			case len(item.Document.Describes) == 0:
				freshness = "no describes"
			case item.NeverVerified && lastVerified != "" && !strings.Contains(lastVerified, " @ "):
				freshness = "date-only stamp, run tusker docs verify " + item.Document.Subject
			case item.NeverVerified:
				freshness = "never verified"
			case item.Stale:
				freshness = "STALE — " + freshness
			}
			fmt.Printf("%s — %s — %s\n", item.Document.Path, item.Document.Subject, freshness)
		}
		if len(gaps) > 0 && !staleOnly {
			fmt.Println("\nCoverage gaps:")
			for _, gap := range gaps {
				fmt.Printf("  %s\n", gap)
			}
		}
	}
	if staleOnly && args.Bool("strict") && staleCount > 0 {
		err := tuskerError("DOCS_STALE", fmt.Sprintf("%d stale document(s): described code changed since last_verified", staleCount))
		if args.Bool("json") {
			return afterResultEmitted(err)
		}
		return err
	}
	return nil
}

// docsUnbuiltCmd lists drift/partial decisions with their open owners so
// decided-but-unbuilt work stays visible.
func docsUnbuiltCmd(vaultPath string) error {
	notes, err := listAllNotes(vaultPath)
	if err != nil {
		return err
	}
	unbuilt, err := v7UnbuiltDecisions(vaultPath, notes)
	if err != nil {
		return err
	}
	for _, item := range unbuilt {
		age, owners := "age unknown", "NONE"
		if item.AgeDays >= 0 {
			age = fmt.Sprintf("%dd", item.AgeDays)
		}
		if len(item.Owners) > 0 {
			owners = strings.Join(item.Owners, ", ")
		}
		fmt.Printf("%s  %s  owners: %s\n", item.Document.Path, age, owners)
	}
	return nil
}

func docsVerifyCmd(args Args) error {
	subject := positionalPhrase(args)
	if subject == "" {
		return tuskerError(errorMissingArg, "docs verify needs a subject, for example: tusker docs verify worktree-lifecycle")
	}
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	date := time.Now().Local().Format("2006-01-02")
	repoRoot := v7RepoRoot(vaultPath)
	path, err := docgraph.StampDocument(repoRoot, subject, date)
	if err != nil {
		if errors.Is(err, docgraph.ErrDocumentNotFound) {
			return tuskerError(errorNotFound, fmt.Sprintf("document subject %q does not exist", subject))
		}
		return err
	}
	if args.Bool("json") {
		commit, commitErr := docgraph.CurrentCommit(repoRoot)
		if commitErr != nil {
			return commitErr
		}
		emitJSON(map[string]any{"ok": true, "path": path, "subject": subject, "last_verified": date + " @ " + commit})
		return nil
	}
	fmt.Printf("Verified %s (%s)\n", subject, path)
	return nil
}

const docsTouchRuleDefault = "warn"

func v7DocsTouchRule(vaultPath string) (string, error) {
	resolved, err := resolveTuskerConfig(vaultPath)
	if err != nil {
		return "", err
	}
	rule := docsTouchRuleDefault
	if value, ok := lookupConfigValue(resolved.Raw, "docs.touch_rule"); ok {
		rule = strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
	}
	switch rule {
	case "off", "warn", "block":
		return rule, nil
	default:
		return "", tuskerError(errorConfigInvalid, `docs.touch_rule must be one of "warn", "block", or "off"`)
	}
}

func v7DocTouchCheck(vaultPath string, task Note) error {
	rule, err := v7DocsTouchRule(vaultPath)
	if err != nil {
		return err
	}
	if rule == "off" {
		return nil
	}
	corpus, _, err := docgraph.LoadRepository(v7RepoRoot(vaultPath))
	if err != nil {
		return err
	}
	hasDescribes := false
	for _, doc := range corpus.Documents {
		if len(doc.Describes) > 0 {
			hasDescribes = true
			break
		}
	}
	if !hasDescribes {
		return nil
	}
	changed, available := v7DocTouchChangedPaths(vaultPath, task)
	if !available {
		message := fmt.Sprintf("doc-touch check unavailable for %s; run tusker gate-run/land to check documentation drift", stringField(task.Data, "id"))
		if rule == "block" {
			return tuskerError("DOC_TOUCH_AUTHORITY_UNAVAILABLE", "close blocked: "+message, withHint("record a resolvable task source/base commit or use docs.touch_rule: warn during probation"))
		}
		fmt.Fprintln(os.Stderr, "warning: "+message)
		return nil
	}
	report := docgraph.CheckDocTouch(corpus, changed, parseV7DocTouchWaivers(task.Body))
	if len(report.Missing) == 0 {
		return nil
	}
	for _, doc := range report.Missing {
		fmt.Fprintf(os.Stderr, "warning: doc-touch drift: %s (%s) describes changed code; edit the doc in this diff or add `doc_unchanged | %s | waived | <reason>` to Verification\n", doc.Subject, doc.Path, doc.Subject)
	}
	if rule == "block" {
		missing := make([]string, 0, len(report.Missing))
		for _, doc := range report.Missing {
			missing = append(missing, doc.Subject)
		}
		return tuskerError("DOC_TOUCH_DRIFT", "close blocked by documentation drift: "+strings.Join(missing, ", "), withContext(map[string]any{"documents": missing, "changed_paths": changed}))
	}
	return nil
}

func parseV7DocTouchWaivers(body string) map[string]bool {
	waivers := map[string]bool{}
	for _, row := range parseV7VerificationRows(body) {
		if !strings.EqualFold(strings.TrimSpace(row.CoverText), "doc_unchanged") || !strings.EqualFold(strings.TrimSpace(row.Result), "waived") {
			continue
		}
		subject := strings.TrimSpace(row.Check)
		if subject != "" && strings.TrimSpace(row.Notes) != "" {
			waivers[subject] = true
		}
	}
	return waivers
}

func v7DocTouchChangedPaths(vaultPath string, task Note) ([]string, bool) {
	repoRoot := v7RepoRoot(vaultPath)
	if !v7GitRepo(repoRoot) {
		return nil, false
	}
	source := firstNonEmpty(
		stringField(task.Data, "source_sha"),
		stringField(task.Data, "source_commit"),
		stringField(task.Data, "source_branch_sha"),
	)
	if source != "" {
		if base := v7DocTouchBaseRevision(vaultPath, task); base != "" {
			if output, err := gitCombined(repoRoot, "diff", "--name-only", "-z", base+".."+source); err == nil {
				return splitGitPaths(output), true
			}
		}
		if output, err := gitCombined(repoRoot, "diff", "--name-only", "-z", source+"^", source); err == nil {
			return splitGitPaths(output), true
		}
		if output, err := gitCombined(repoRoot, "diff-tree", "--root", "--no-commit-id", "--name-only", "-r", "-z", source); err == nil {
			return splitGitPaths(output), true
		}
	}
	branch := strings.TrimSpace(stringField(task.Data, "branch"))
	if branch == "" {
		branch = v7TaskBranchName(stringField(task.Data, "id"))
	}
	if head, ok := gitRevParse(repoRoot, branch+"^{commit}"); ok {
		if output, err := gitCombined(repoRoot, "diff", "--name-only", "-z", head+"^", head); err == nil {
			return splitGitPaths(output), true
		}
	}
	return nil, false
}

// v7DocTouchBaseRevision resolves the recorded task/work range when one is
// available. A single source commit is only the fallback: close-time drift
// needs every path changed since the implementation branch's reviewed base.
func v7DocTouchBaseRevision(vaultPath string, task Note) string {
	for _, key := range []string{"base_sha", "source_base_sha", "branch_base_sha", "review_base_sha", "integration_base_sha"} {
		if value := strings.TrimSpace(stringField(task.Data, key)); value != "" {
			return value
		}
	}
	waveID := strings.TrimSpace(stringField(task.Data, "wave"))
	if waveID == "" {
		return ""
	}
	idx, err := loadV7Index(vaultPath)
	if err != nil {
		return ""
	}
	if wave, ok := idx.Waves[waveID]; ok {
		return strings.TrimSpace(stringField(wave.Data, "integration_base_sha"))
	}
	return ""
}

func splitGitPaths(output string) []string {
	seen := map[string]bool{}
	var paths []string
	for _, path := range strings.Split(output, "\x00") {
		path = filepath.ToSlash(filepath.Clean(path))
		if path != "" && path != "." && !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}

func docsFindCmd(args Args) error {
	query := positionalPhrase(args)
	if query == "" {
		return tuskerError(errorMissingArg, "docs find needs a query, for example: tusker docs find worktree")
	}
	options := docgraph.FindOptions{
		Domain: strings.TrimSpace(args.String("domain")),
		Topic:  strings.TrimSpace(args.String("topic")),
		Kind:   strings.TrimSpace(args.String("kind")),
		Status: strings.TrimSpace(args.String("status")),
	}
	if raw := strings.TrimSpace(args.String("limit")); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit <= 0 {
			return tuskerError(errorInvalidArg, "docs find --limit must be a positive number, got: "+raw)
		}
		options.Limit = limit
	}
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	corpus, _, err := docgraph.LoadRepository(v7RepoRoot(vaultPath))
	if err != nil {
		return err
	}
	result := docgraph.Find(corpus, query, options)
	weak := docsFindWeak(result)
	var tree *docgraph.DocsTree
	if weak || args.Bool("tree") {
		cfg, err := docgraph.LoadConfig(v7RepoRoot(vaultPath))
		if err != nil {
			return tuskerError(errorConfigInvalid, err.Error())
		}
		built := docgraph.BuildTree(corpus, cfg)
		tree = &built
	}
	if args.Bool("json") {
		emitJSON(struct {
			docgraph.FindResult
			Weak bool               `json:"weak"`
			Tree *docgraph.DocsTree `json:"tree,omitempty"`
		}{result, weak, tree})
		return nil
	}
	fmt.Print(renderDocsFind(result, docsStockSkipLines(corpus)))
	if tree != nil {
		names := make([]string, 0, len(tree.Domains))
		for _, domain := range tree.Domains {
			names = append(names, domain.Name)
		}
		lead := "try --domain"
		if weak {
			lead = "No strong match; try --domain"
		}
		fmt.Printf("%s: %s (tusker docs tree --domain <name>)\n", lead, strings.Join(names, ", "))
	}
	return nil
}

// docsStockSkipMinimum is how many documents must share a skip_when for it to
// count as boilerplate; a stock line tells a reader nothing and is not printed.
const docsStockSkipMinimum = 10

// docsStockSkipLines returns the skip_when texts shared by many documents.
func docsStockSkipLines(corpus docgraph.Corpus) map[string]bool {
	counts := map[string]int{}
	for _, doc := range corpus.Documents {
		if text := strings.Join(strings.Fields(scalarString(doc.Raw["skip_when"])), " "); text != "" {
			counts[text]++
		}
	}
	stock := map[string]bool{}
	for text, n := range counts {
		if n >= docsStockSkipMinimum {
			stock[text] = true
		}
	}
	return stock
}

func scalarString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

// docsFindWeakScore is the per-term score below which the best hit is weak:
// under it, the average term reached no keyword, title or subject (read_when,
// question, verdict or body only). Chosen on rzn (1,063 docs): on-topic
// queries score 5 to 10 per term ("flaky tests" 5, "backup restore" 8);
// misses score 1 to 4.5 ("kubernetes" 1, "disk space" 4 on the wrong doc,
// "prompt injection" 4 on a credential-injection survey).
const docsFindWeakScore = 5

// docsFindWeak reports a miss worth showing the tree for: nothing matched,
// only some terms matched anywhere, or the best hit is a body scrape.
func docsFindWeak(result docgraph.FindResult) bool {
	if len(result.Matches) == 0 || result.AnyTerm {
		return true
	}
	terms := len(strings.Fields(result.Query))
	if terms == 0 {
		terms = 1
	}
	return result.Matches[0].Score < docsFindWeakScore*terms
}

func docsTreeCmd(args Args) error {
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	repoRoot := v7RepoRoot(vaultPath)
	cfg, err := docgraph.LoadConfig(repoRoot)
	if err != nil {
		return tuskerError(errorConfigInvalid, err.Error())
	}
	corpus, _, err := docgraph.LoadRepository(repoRoot)
	if err != nil {
		return err
	}
	if domain := strings.TrimSpace(args.String("domain")); domain != "" && domain != "true" {
		tree, err := docgraph.BuildDomainTree(corpus, cfg, domain, args.String("topic"))
		if err != nil {
			return tuskerError(errorInvalidArg, err.Error())
		}
		if args.Bool("json") {
			emitJSON(tree)
			return nil
		}
		fmt.Print(tree.Render())
		return nil
	} else if domain == "true" {
		return tuskerError(errorMissingArg, "docs tree --domain needs a domain name")
	}
	tree := docgraph.BuildTree(corpus, cfg)
	if args.Bool("json") {
		emitJSON(tree)
		return nil
	}
	fmt.Print(tree.Render())
	return nil
}

// renderDocsFind prints two lines per hit: `path:line  kind/status`, then
// `  read_when · > best line`. skip_when appears only when it is not a stock
// line shared by many documents. A truncated answer ends with the exact
// command that shows the rest.
func renderDocsFind(result docgraph.FindResult, stockSkip map[string]bool) string {
	var builder strings.Builder
	if len(result.Matches) == 0 {
		fmt.Fprintf(&builder, "No document matches %q.\n", result.Query)
		if len(result.Suggestions) > 0 {
			builder.WriteString("Closest subjects:\n")
			for _, suggestion := range result.Suggestions {
				fmt.Fprintf(&builder, "  %s\n", suggestion)
			}
		}
		return builder.String()
	}
	for _, match := range result.Matches {
		head := match.Path
		if match.LineNumber > 0 {
			head += ":" + strconv.Itoa(match.LineNumber)
		}
		kind := string(match.Kind)
		if match.Status != "" {
			kind += "/" + match.Status
		}
		head += "  " + kind
		if match.ResolvedFrom != "" {
			head += "  (was " + match.ResolvedFrom + ")"
		}
		builder.WriteString(head + "\n")
		var parts []string
		if match.ReadWhen != "" {
			parts = append(parts, match.ReadWhen)
		}
		if match.SkipWhen != "" && !stockSkip[match.SkipWhen] {
			parts = append(parts, "skip: "+match.SkipWhen)
		}
		line := strings.Join(parts, " · ")
		if match.Line != "" {
			if line != "" {
				line += " · "
			}
			line += "> " + clipLine(match.Line, 120)
		}
		if line != "" {
			fmt.Fprintf(&builder, "  %s\n", line)
		}
	}
	if result.Truncated {
		fmt.Fprintf(&builder, "+%d more: tusker docs find %s --limit %d (or narrow with --domain, --topic, --kind, --status)\n", result.TotalMatches-len(result.Matches), strconv.Quote(result.Query), result.TotalMatches)
	}
	return builder.String()
}

func docsMapCmd(args Args) error {
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	repoRoot := v7RepoRoot(vaultPath)
	if args.Bool("dry-run") {
		return docsMapDryRun(repoRoot, args.Bool("json"))
	}
	if args.Bool("staged") {
		return docsMapStagedCmd(repoRoot, args.Bool("json"))
	}
	err = docgraph.WriteDocsMap(repoRoot)
	mapErr, malformed := err.(*docgraph.MapError)
	if err != nil && !malformed {
		return err
	}
	// The domain maps are written either way; a malformed graph only keeps
	// the overview diagram and graph.json from regenerating.
	if args.Bool("json") {
		result := map[string]any{"ok": true}
		if malformed {
			result["graph_defects"] = mapErr.Defects
		}
		emitJSON(result)
		return nil
	}
	if malformed {
		fmt.Printf("Docs map regenerated. Overview diagram and graph.json not regenerated: %d graph defect%s; run `tusker check --only docs`.\n", len(mapErr.Defects), plural(len(mapErr.Defects)))
		return nil
	}
	fmt.Println("Docs map, index, and graph regenerated.")
	return nil
}

// docsMapStagedCmd renders the maps from the staged docs and stages them,
// leaving other lanes' unstaged edits out of the commit's map.
func docsMapStagedCmd(repoRoot string, asJSON bool) error {
	result, err := docgraph.WriteStagedDocsMap(repoRoot)
	if err != nil {
		return err
	}
	if asJSON {
		emitJSON(result)
		return nil
	}
	if len(result.Staged)+len(result.Removed) == 0 {
		fmt.Println("Staged docs map already matches the staged docs.")
		return nil
	}
	for _, rel := range result.Staged {
		fmt.Printf("staged: %s\n", rel)
	}
	for _, rel := range result.Removed {
		fmt.Printf("removed from index: %s\n", rel)
	}
	if kept := len(result.Staged) + len(result.Removed) - len(result.WorkingTree); kept > 0 {
		fmt.Printf("%d working-tree cop%s had unstaged edits and %s left alone.\n", kept, map[bool]string{true: "y", false: "ies"}[kept == 1], map[bool]string{true: "was", false: "were"}[kept == 1])
	}
	return nil
}

// docsMapDryRun lists each map file with its line count and whether it would
// change, writing nothing. --json includes the rendered content.
func docsMapDryRun(repoRoot string, asJSON bool) error {
	files, err := docgraph.MapFiles(repoRoot)
	if err != nil {
		return err
	}
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	rows := make([]map[string]any, 0, len(paths))
	for _, path := range paths {
		current, readErr := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(path)))
		state := "unchanged"
		switch {
		case readErr != nil:
			state = "new"
		case string(current) != files[path]:
			state = "changed"
		}
		lines := strings.Count(files[path], "\n")
		if asJSON {
			rows = append(rows, map[string]any{"path": path, "lines": lines, "state": state, "content": files[path]})
		} else {
			fmt.Printf("%s  %d lines  %s\n", path, lines, state)
		}
	}
	issues, err := docgraph.MapIssues(repoRoot, files)
	if err != nil {
		return err
	}
	for _, issue := range issues {
		if _, written := files[issue.Path]; written {
			continue
		}
		if asJSON {
			rows = append(rows, map[string]any{"path": issue.Path, "state": "deleted"})
		} else {
			fmt.Printf("%s  deleted\n", issue.Path)
		}
	}
	if asJSON {
		emitJSON(map[string]any{"dry_run": true, "files": rows})
	}
	return nil
}

var docsDomainPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// docsPortableKind normalizes the --kind flag to its portable document kind.
// "spec" stays accepted as the compatibility spelling for proposal.
func docsPortableKind(raw string) (docgraph.Kind, bool) {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "", "doc":
		return docgraph.KindDoc, true
	case "proposal", "spec":
		return docgraph.KindProposal, true
	case "decision":
		return docgraph.KindDecision, true
	case "evidence":
		return docgraph.KindEvidence, true
	default:
		return "", false
	}
}

// docsNewPlan is where a new document goes and what it starts as. The
// shaped plan (a docs.yaml domain list) and the legacy plan differ only here.
type docsNewPlan struct {
	subject  string
	relative string
	scaffold string
	index    bool
	validate func(docgraph.Corpus, docgraph.Document) []docgraph.Issue
}

func docsNewCmd(args Args) error {
	phrase := positionalPhrase(args)
	if phrase == "" {
		return tuskerError(errorMissingArg, "docs new needs a subject, for example: tusker new doc worktree-lifecycle --domain engineering --topics build")
	}
	kind, ok := docsPortableKind(args.String("kind"))
	if !ok {
		return tuskerError(errorInvalidArg, `docs new --kind must be "doc", "decision", "proposal" or "evidence" ("spec" means proposal), got: `+strings.TrimSpace(args.String("kind")))
	}
	// Every managed document carries one-line triage that docs find and
	// browse show agents before they open it, so creation requires both.
	readWhen := strings.Join(strings.Fields(args.String("read-when")), " ")
	skipWhen := strings.Join(strings.Fields(args.String("skip-when")), " ")
	if readWhen == "" || skipWhen == "" {
		return tuskerError(errorMissingArg, `docs new needs --read-when and --skip-when, one line each, for example: --read-when "Changing worktree creation or cleanup." --skip-when "You need task lifecycle rather than worktree mechanics."`)
	}

	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	repoRoot := v7RepoRoot(vaultPath)
	cfg, err := docgraph.LoadConfig(repoRoot)
	if err != nil {
		return tuskerError(errorConfigInvalid, err.Error())
	}
	corpus, _, err := docgraph.LoadRepository(repoRoot)
	if err != nil {
		return err
	}
	var plan docsNewPlan
	if cfg.Shaped() {
		plan, err = docsPlanShaped(args, cfg, phrase, kind, readWhen, skipWhen)
	} else {
		plan, err = docsPlanLegacy(args, corpus, phrase, kind, readWhen, skipWhen)
	}
	if err != nil {
		return err
	}
	subject, relative, scaffold := plan.subject, plan.relative, plan.scaffold
	for _, doc := range corpus.Documents {
		existing := strings.TrimSpace(doc.Subject)
		if strings.EqualFold(existing, subject) || strings.EqualFold(existing, phrase) {
			return tuskerError(errorAlreadyExists, fmt.Sprintf("a document about %q already exists at %s; update it in place instead of starting a second copy", existing, doc.Path))
		}
	}
	absolute := filepath.Join(repoRoot, filepath.FromSlash(relative))
	if fileExists(absolute) {
		if plan.index {
			return tuskerError(errorAlreadyExists, "domain index already exists at "+relative+"; update it in place instead of recreating it")
		}
		return tuskerError(errorAlreadyExists, "a file already exists at "+relative+"; pick a different subject or update that file")
	}
	var predecessor *docsSupersession
	if old := strings.TrimSpace(args.String("supersedes")); old != "" {
		if predecessor, err = docsPrepareSupersession(repoRoot, corpus, old, kind, subject, relative); err != nil {
			return err
		}
		if scaffold, err = docsSetFrontmatterLine(scaffold, "supersedes", old); err != nil {
			return err
		}
		scaffold += "\n" + predecessor.link + "\n"
		// Validate against the corpus as it will be after both writes.
		for i := range corpus.Documents {
			if corpus.Documents[i].Path == predecessor.doc.Path {
				corpus.Documents[i] = predecessor.updated
			}
		}
	}
	candidate, parseErr := docgraph.ParseDocHeaders(relative, []byte(scaffold))
	if parseErr != nil {
		return tuskerError(errorInvalidField, "generated document scaffold is invalid: "+parseErr.Error(), withPath(relative))
	}
	if candidateIssues := plan.validate(corpus, candidate); len(candidateIssues) > 0 {
		return tuskerError(errorInvalidField, "generated document scaffold failed documentation validation", withPath(relative), withContext(candidateIssues))
	}
	if args.Bool("print") {
		result := map[string]any{"ok": true, "path": relative, "subject": subject, "kind": string(kind), "content": scaffold, "written": false}
		if predecessor != nil {
			result["superseded"] = map[string]any{"path": predecessor.doc.Path, "subject": predecessor.doc.Subject, "content": predecessor.content}
		}
		if args.Bool("json") {
			emitJSON(result)
		} else if predecessor != nil {
			fmt.Printf("# %s (new)\n%s\n# %s (superseded)\n%s", relative, scaffold, predecessor.doc.Path, predecessor.content)
		} else {
			fmt.Print(scaffold)
		}
		return nil
	}
	if predecessor == nil {
		if err := docsAdoptWriteText(repoRoot, relative, scaffold); err != nil {
			return err
		}
	} else {
		// Both documents land together or neither does. Apply the ordinary
		// writer's no-symlinked-ancestor rule to both paths, and commit only if
		// the predecessor still holds the bytes the update was prepared from.
		for _, rel := range []string{relative, predecessor.doc.Path} {
			if _, err := docgraph.ReadDocumentFile(repoRoot, rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return tuskerError(errorInvalidTransition, "docs new --supersedes refuses an unsafe document path: "+err.Error(), withPath(rel))
			}
		}
		if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
			return err
		}
		oldAbsolute := filepath.Join(repoRoot, filepath.FromSlash(predecessor.doc.Path))
		writes := map[string]string{absolute: scaffold, oldAbsolute: predecessor.content}
		if docsSupersedeBeforeCommit != nil {
			docsSupersedeBeforeCommit()
		}
		if err := commitV7DocumentWritesExpecting(writes, map[string][]byte{oldAbsolute: predecessor.raw}); err != nil {
			return err
		}
	}
	reminder := ""
	if kind == docgraph.KindEvidence && cfg.Shaped() {
		reminder = docsEvidenceReminder(repoRoot, candidate)
	}
	if args.Bool("json") {
		result := map[string]any{"ok": true, "path": relative, "subject": subject, "kind": string(kind)}
		if predecessor != nil {
			result["superseded"] = predecessor.doc.Path
		}
		if reminder != "" {
			result["reminder"] = reminder
		}
		emitJSON(result)
		return nil
	}
	fmt.Printf("Created %s\n", relative)
	if predecessor != nil {
		fmt.Printf("Superseded %s\n", predecessor.doc.Path)
	}
	if reminder != "" {
		fmt.Println(reminder)
	}
	return nil
}

// docsEvidenceReminder names the findings row a new final evidence document
// still needs: the docs lint fails final evidence its domain's findings.md
// does not name.
func docsEvidenceReminder(repoRoot string, doc docgraph.Document) string {
	domain := docgraph.DeclaredDomain(doc)
	findings := path.Join(docgraph.DocsSystemRoot, domain, "findings.md")
	if !fileExists(filepath.Join(repoRoot, filepath.FromSlash(findings))) {
		return fmt.Sprintf("Next: create %s with `tusker new doc findings --domain %s ...` and add a row linking [[%s]]; tusker check --only docs fails final evidence its domain's findings page does not name.", findings, domain, doc.Subject)
	}
	return fmt.Sprintf("Next: add a row linking [[%s]] to %s (question, current answer, evidence); tusker check --only docs fails final evidence its domain's findings page does not name.", doc.Subject, findings)
}

// docsPlanLegacy places a document in the layout used without a docs.yaml
// domain list: chapters in docs/system or docs/system/domains/<domain>,
// proposals and decisions in their own folders, each parented in the graph.
func docsPlanLegacy(args Args, corpus docgraph.Corpus, subject string, kind docgraph.Kind, readWhen, skipWhen string) (docsNewPlan, error) {
	plan := docsNewPlan{subject: subject, index: args.Bool("index")}
	if kind == docgraph.KindEvidence || strings.TrimSpace(args.String("topics")) != "" {
		return plan, tuskerError(errorInvalidArg, "docs new --kind evidence and --topics need a shaped docs config: list the domains (and topics) in "+docgraph.DocsConfigRelPath)
	}
	domain := strings.TrimSpace(args.String("domain"))
	if domain != "" && !docsDomainPattern.MatchString(domain) {
		return plan, tuskerError(errorInvalidArg, `docs new --domain must be a lowercase slug like "billing", got: `+domain)
	}
	if plan.index && (kind != docgraph.KindDoc || domain == "") {
		return plan, tuskerError(errorInvalidArg, "docs new --index scaffolds a domain reading index: use it with --kind doc (or no --kind) and --domain <name>")
	}
	if domain != "" && kind != docgraph.KindDoc {
		return plan, tuskerError(errorInvalidArg, "docs new --domain applies to docs only; proposals live in docs/system/proposals and decisions in docs/system/decisions")
	}
	var parent, decidesFor string
	var err error
	switch {
	case kind == docgraph.KindDoc && plan.index:
		plan.relative = filepath.ToSlash(filepath.Join("docs/system/domains", domain, "00-index.md"))
		parent, err = docsScaffoldParent(corpus)
	case kind == docgraph.KindDoc && domain != "":
		parent, err = docsDomainIndexSubject(corpus, domain)
		plan.relative = filepath.ToSlash(filepath.Join("docs/system/domains", domain, docsSubjectSlug(subject)+".md"))
	case kind == docgraph.KindDoc:
		plan.relative = filepath.ToSlash(filepath.Join("docs/system", docsSubjectSlug(subject)+".md"))
		parent, err = docsScaffoldParent(corpus)
	case kind == docgraph.KindProposal:
		plan.relative = filepath.ToSlash(filepath.Join("docs/system/proposals", docsSubjectSlug(subject)+".md"))
		parent, err = docsScaffoldParent(corpus)
	default: // docgraph.KindDecision
		plan.relative = filepath.ToSlash(filepath.Join("docs/system/decisions", docsSubjectSlug(subject)+".md"))
		parent, err = docsScaffoldParent(corpus)
		decidesFor = strings.TrimSpace(args.String("decides-for"))
		if decidesFor == "" {
			decidesFor = parent
		}
	}
	if err != nil {
		return plan, err
	}
	plan.scaffold = docsScaffoldPortable(subject, kind, parent, decidesFor, readWhen, skipWhen)
	// Validate the candidate inside the real corpus so parent, decides_for
	// and index chains resolve, but only fail on issues attached to the new
	// file: unrelated corpus debt must not block creation.
	plan.validate = func(corpus docgraph.Corpus, candidate docgraph.Document) []docgraph.Issue {
		var issues []docgraph.Issue
		for _, issue := range docgraph.ValidateCorpus(docgraph.Corpus{Documents: append(append([]docgraph.Document{}, corpus.Documents...), candidate)}) {
			if issue.Path == candidate.Path {
				issues = append(issues, issue)
			}
		}
		return issues
	}
	return plan, nil
}

// docsShapedStatus is the status a new document starts in: a doc is current,
// a proposal proposed, a decision (it records a ruling) accepted, and
// evidence final.
var docsShapedStatus = map[docgraph.Kind]string{
	docgraph.KindDoc:      "current",
	docgraph.KindProposal: "proposed",
	docgraph.KindDecision: "accepted",
	docgraph.KindEvidence: "final",
}

// docsPlanShaped places a document under a docs.yaml domain list:
// docs/system/<domain>/<subject>.md, subject equal to the file name slug,
// and every field the shaped lint requires for its kind.
func docsPlanShaped(args Args, cfg docgraph.Config, phrase string, kind docgraph.Kind, readWhen, skipWhen string) (docsNewPlan, error) {
	plan := docsNewPlan{subject: docsSubjectSlug(phrase)}
	if args.Bool("index") {
		return plan, tuskerError(errorInvalidArg, "docs new --index is for the legacy layout; with domains in "+docgraph.DocsConfigRelPath+" a domain needs no index file (tusker docs tree lists it)")
	}
	required := func(flag, example string) (string, error) {
		value := strings.Join(strings.Fields(args.String(flag)), " ")
		if value == "" {
			return "", tuskerError(errorMissingArg, fmt.Sprintf("docs new --kind %s needs --%s, for example: --%s %s", kind, flag, flag, example))
		}
		return value, nil
	}
	domain := docsConfigured(cfg.Domains, args.String("domain"))
	if raw := strings.TrimSpace(args.String("domain")); domain == "" && raw != "" {
		return plan, tuskerError(errorInvalidArg, fmt.Sprintf("docs new --domain %q is not in %s; use one of: %s", raw, docgraph.DocsConfigRelPath, strings.Join(cfg.Domains, ", ")))
	}
	if domain == "" {
		return plan, tuskerError(errorMissingArg, fmt.Sprintf("docs new needs --domain, one of: %s (from %s)", strings.Join(cfg.Domains, ", "), docgraph.DocsConfigRelPath))
	}
	if plan.subject == "findings" {
		plan.subject = domain + "-findings"
	}
	var topics []string
	for _, raw := range splitCSV(args.String("topics")) {
		topic := docsConfigured(cfg.Topics, raw)
		if topic == "" {
			return plan, tuskerError(errorInvalidArg, fmt.Sprintf("docs new --topics: %q is not in the closed list (%s)", raw, strings.Join(cfg.Topics, ", ")))
		}
		if !containsString(topics, topic) {
			topics = append(topics, topic)
		}
	}
	if len(topics) == 0 || len(topics) > 3 {
		return plan, tuskerError(errorMissingArg, fmt.Sprintf("docs new needs --topics, one to three (got %d) of: %s", len(topics), strings.Join(cfg.Topics, ", ")))
	}
	status := strings.ToLower(strings.TrimSpace(args.String("status")))
	if status == "" {
		status = docsShapedStatus[kind]
	}
	if status == "superseded" || !containsString(docgraph.LifecycleValues(kind), status) {
		return plan, tuskerError(errorInvalidArg, fmt.Sprintf("docs new --status %q is not a starting status for %s; use one of %s except superseded (supersede with --supersedes)", status, kind, strings.Join(docgraph.LifecycleValues(kind), ", ")))
	}
	today := time.Now().Local().Format("2006-01-02")
	quoted := func(values []string) string {
		out := make([]string, len(values))
		for i, value := range values {
			out[i] = strconv.Quote(value)
		}
		return "[" + strings.Join(out, ", ") + "]"
	}
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "kind: %s\nsubject: %s\ndomain: %s\ntopics: [%s]\nstatus: %s\n", kind, plan.subject, domain, strings.Join(topics, ", "), status)
	fmt.Fprintf(&b, "keywords: %s\n", quoted(splitCSV(args.String("keywords"))))
	fmt.Fprintf(&b, "read_when: %s\nskip_when: %s\ncreated: %s\n", strconv.Quote(readWhen), strconv.Quote(skipWhen), today)
	body := ""
	switch kind {
	case docgraph.KindDecision:
		decidedBy, err := required("decided-by", `"Sarav"`)
		if err != nil {
			return plan, err
		}
		fmt.Fprintf(&b, "decided_by: %s\n", strconv.Quote(decidedBy))
		if decidesFor := strings.TrimSpace(args.String("decides-for")); decidesFor != "" {
			fmt.Fprintf(&b, "decides_for: %s\n", decidesFor)
		}
	case docgraph.KindEvidence:
		question, err := required("question", `"Does X beat Y on Z?"`)
		if err != nil {
			return plan, err
		}
		verdict, err := required("verdict", `"Yes: X is 30% faster on the cx43 run of 8 Dec."`)
		if err != nil {
			return plan, err
		}
		date := strings.TrimSpace(args.String("date"))
		if date == "" {
			date = today
		} else if _, err := time.Parse("2006-01-02", date); err != nil {
			return plan, tuskerError(errorInvalidArg, "docs new --date must be YYYY-MM-DD (the day the result was measured), got: "+date)
		}
		fmt.Fprintf(&b, "question: %s\nverdict: %s\ndate: %s\nraw: %s\n", strconv.Quote(question), strconv.Quote(verdict), date, quoted(splitCSV(args.String("raw"))))
		body = "\n**Answer.** " + verdict + "\n"
	}
	b.WriteString("---\n\n")
	fmt.Fprintf(&b, "# %s\n%s", docsTitle(phrase, plan.subject), body)
	plan.scaffold = b.String()
	plan.relative = path.Join(docgraph.DocsSystemRoot, domain, plan.subject+".md")
	if kind == docgraph.KindDoc && plan.subject == domain+"-findings" {
		// A domain's findings page is findings.md; its subject keeps the
		// domain prefix so subjects stay unique across domains.
		plan.relative = path.Join(docgraph.DocsSystemRoot, domain, "findings.md")
	}
	plan.validate = func(corpus docgraph.Corpus, candidate docgraph.Document) []docgraph.Issue {
		return docgraph.ValidateShapedCandidate(corpus, cfg, candidate)
	}
	return plan, nil
}

// docsConfigured returns the configured spelling of value, or "" when the
// closed list does not hold it.
func docsConfigured(allowed []string, value string) string {
	value = strings.TrimSpace(value)
	for _, candidate := range allowed {
		if value != "" && strings.EqualFold(candidate, value) {
			return candidate
		}
	}
	return ""
}

// docsTitle is the H1: the subject as typed, or a readable form of a slug.
func docsTitle(phrase, slug string) string {
	if docsSubjectSlug(phrase) != phrase {
		return phrase
	}
	title := strings.ReplaceAll(slug, "-", " ")
	return strings.ToUpper(title[:1]) + title[1:]
}

// docsSupersession is the prepared predecessor side of docs new --supersedes:
// the old document, its rewritten bytes, and the body link for the new doc.
type docsSupersession struct {
	doc     docgraph.Document
	raw     []byte
	updated docgraph.Document
	content string
	link    string
}

// docsPrepareSupersession checks every refusal case before anything is
// written: missing subject, already superseded, kind family mismatch, and
// uncommitted changes to the old document.
func docsPrepareSupersession(repoRoot string, corpus docgraph.Corpus, oldSubject string, kind docgraph.Kind, newSubject, newRelative string) (*docsSupersession, error) {
	var old *docgraph.Document
	for i := range corpus.Documents {
		if strings.EqualFold(strings.TrimSpace(corpus.Documents[i].Subject), oldSubject) {
			old = &corpus.Documents[i]
			break
		}
	}
	if old == nil {
		return nil, tuskerError(errorNotFound, fmt.Sprintf("docs new --supersedes: no document has subject %q", oldSubject))
	}
	if strings.EqualFold(strings.TrimSpace(old.Status), "superseded") {
		return nil, tuskerError(errorInvalidTransition, fmt.Sprintf("docs new --supersedes: %q is already superseded by %q; supersede that document instead", old.Subject, old.SupersededBy), withPath(old.Path))
	}
	if docsKindFamily(old.Kind) != docsKindFamily(kind) {
		return nil, tuskerError(errorInvalidArg, fmt.Sprintf("docs new --supersedes: %q is a %s, which a %s cannot supersede; use a matching --kind", old.Subject, docsKindFamily(old.Kind), docsKindFamily(kind)), withPath(old.Path))
	}
	if docsPathDirty(repoRoot, old.Path) {
		return nil, tuskerError(errorInvalidTransition, fmt.Sprintf("docs new --supersedes: %s has uncommitted changes; commit, stash, or restore it first", old.Path), withPath(old.Path))
	}
	raw, err := docgraph.ReadDocumentFile(repoRoot, old.Path)
	if err != nil {
		return nil, err
	}
	content, err := docsSetFrontmatterLine(string(raw), "status", "superseded")
	if err == nil {
		content, err = docsSetFrontmatterLine(content, "superseded_by", newSubject)
	}
	if err != nil {
		return nil, tuskerError(errorInvalidField, "docs new --supersedes cannot rewrite "+old.Path+": "+err.Error(), withPath(old.Path))
	}
	updated, err := docgraph.ParseDocHeaders(old.Path, []byte(content))
	if err != nil {
		return nil, tuskerError(errorInvalidField, "docs new --supersedes produced an invalid header for "+old.Path+": "+err.Error(), withPath(old.Path))
	}
	target, err := filepath.Rel(filepath.Dir(filepath.FromSlash(newRelative)), filepath.FromSlash(old.Path))
	if err != nil {
		return nil, err
	}
	return &docsSupersession{
		doc:     *old,
		raw:     raw,
		updated: updated,
		content: content,
		link:    fmt.Sprintf("Supersedes [%s](%s).", old.Subject, filepath.ToSlash(target)),
	}, nil
}

// docsSupersedeBeforeCommit is a test hook run after the predecessor update
// is prepared and before the guarded commit.
var docsSupersedeBeforeCommit func()

// docsPathDirty reports whether git shows any change (including untracked)
// for relative. Outside a git work tree (linked worktrees included) it
// reports clean; a git failure inside a work tree counts as dirty.
func docsPathDirty(repoRoot, relative string) bool {
	inside, err := exec.Command("git", "-C", repoRoot, "rev-parse", "--is-inside-work-tree").Output()
	if err != nil || strings.TrimSpace(string(inside)) != "true" {
		return false
	}
	out, err := exec.Command("git", "-C", repoRoot, "status", "--porcelain", "--", relative).Output()
	return err != nil || strings.TrimSpace(string(out)) != ""
}

// docsKindFamily groups kinds that may supersede each other: docs (including
// legacy canonical), proposals (spec is a proposal), and decisions.
func docsKindFamily(kind docgraph.Kind) docgraph.Kind {
	if kind.IsCanonicalFamily() {
		return docgraph.KindDoc
	}
	return kind
}

// docsSetFrontmatterLine replaces the top-level `key:` line in the front
// matter, or appends one before the closing fence. The body is untouched.
func docsSetFrontmatterLine(content, key, value string) (string, error) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(content, "---\n") {
		return "", fmt.Errorf("missing YAML front matter")
	}
	lines := strings.SplitAfter(content, "\n")
	entry := key + ": " + value + "\n"
	for i := 1; i < len(lines); i++ {
		line := strings.TrimSuffix(lines[i], "\n")
		if strings.TrimSpace(line) == "---" {
			lines = append(lines[:i], append([]string{entry}, lines[i:]...)...)
			return strings.Join(lines, ""), nil
		}
		if strings.HasPrefix(line, key+":") {
			lines[i] = entry
			return strings.Join(lines, ""), nil
		}
	}
	return "", fmt.Errorf("front matter has no closing --- line")
}

func positionalPhrase(args Args) string {
	return strings.TrimSpace(strings.ReplaceAll(args.String("_pos"), "\n", " "))
}

var docsSlugPattern = regexp.MustCompile(`[^a-z0-9]+`)

func docsSubjectSlug(subject string) string {
	slug := docsSlugPattern.ReplaceAllString(strings.ToLower(strings.TrimSpace(subject)), "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return "untitled"
	}
	return slug
}

// docsScaffoldPortable renders a creation scaffold with an explicit portable
// kind and kind-specific lifecycle. Creation never claims code conformance:
// new documents start unverified and new proposals start proposed.
func docsScaffoldPortable(subject string, kind docgraph.Kind, parent, decidesFor, readWhen, skipWhen string) string {
	created := time.Now().Local().Format("2006-01-02")
	var builder strings.Builder
	builder.WriteString("---\n")
	fmt.Fprintf(&builder, "kind: %s                # doc, proposal, or decision\n", string(kind))
	fmt.Fprintf(&builder, "subject: %s            # unique key; the one right name for this document\n", subject)
	builder.WriteString("keywords: []            # search aliases a reader might type instead of the subject\n")
	fmt.Fprintf(&builder, "part_of: %s       # subject of the parent document this sits under\n", parent)
	builder.WriteString("describes: []           # coarse repository paths this document explains\n")
	switch kind {
	case docgraph.KindProposal:
		builder.WriteString("status: proposed        # proposed, accepted, implemented, or superseded (acceptance records intent, not proof)\n")
	case docgraph.KindDecision:
		builder.WriteString("status: proposed        # proposed, accepted, or superseded\n")
		fmt.Fprintf(&builder, "decides_for: %s  # proposal or spec subject this decision settles\n", decidesFor)
	default:
		builder.WriteString("status: current         # current, or superseded (then set superseded_by)\n")
	}
	if kind == docgraph.KindDoc {
		// A fresh chapter governs no code until its author lists describes;
		// claiming unverified with empty describes would fail DOC_DESCRIBES_REQUIRED.
		builder.WriteString("code_conformance: not_applicable # once describes lists code, set unverified (or matches with a last_verified stamp)\n")
	} else {
		builder.WriteString("code_conformance: unverified # unverified, matches, drift, or not_applicable; matches needs last_verified scope and stamp\n")
	}
	fmt.Fprintf(&builder, "created: %s      # date this document was first written\n", created)
	builder.WriteString("last_verified:          # date @ commit this document was last checked against code\n")
	fmt.Fprintf(&builder, "read_when: %s # one line: when a reader should open this\n", strconv.Quote(readWhen))
	fmt.Fprintf(&builder, "skip_when: %s # one line: when a reader should look elsewhere\n", strconv.Quote(skipWhen))
	if kind == docgraph.KindProposal {
		builder.WriteString("updates: []             # current documents this change will update when implemented\n")
		builder.WriteString("sources: []             # links or records supporting this contract\n")
		builder.WriteString("decisions_locked: false # set true only when its updates are ready to land\n")
	}
	builder.WriteString("---\n\n")
	fmt.Fprintf(&builder, "# %s\n", subject)
	return builder.String()
}

// docsDomainIndexSubject returns the reading parent for a domain chapter: the
// subject of docs/system/domains/<domain>/00-index.md. A missing index names
// the exact scaffold command instead of silently parenting under overview.
func docsDomainIndexSubject(corpus docgraph.Corpus, domain string) (string, error) {
	want := filepath.ToSlash(filepath.Join("docs/system/domains", domain, "00-index.md"))
	for _, doc := range corpus.Documents {
		if filepath.ToSlash(filepath.Clean(doc.Path)) != want {
			continue
		}
		if subject := strings.TrimSpace(doc.Subject); subject != "" {
			return subject, nil
		}
		break
	}
	return "", tuskerError(errorInvalidField, fmt.Sprintf("docs new cannot select a parent: %s is missing or declares no subject; create it with: tusker new doc <subject> --domain %s --index", want, domain))
}

func docsScaffoldParent(corpus docgraph.Corpus) (string, error) {
	for _, doc := range corpus.Documents {
		if filepath.ToSlash(filepath.Clean(doc.Path)) != "docs/system/00-overview.md" {
			continue
		}
		if subject := strings.TrimSpace(doc.Subject); subject != "" {
			return subject, nil
		}
		break
	}
	return "", tuskerError(errorInvalidField, "docs new cannot select a parent: docs/system/00-overview.md must declare a subject; run tusker init or repair that managed root, then retry")
}
