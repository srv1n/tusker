package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"tusker/internal/docgraph"
)

type docsCheckIssue struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
	Repair  string `json:"repair"`
}

type docsCheckResult struct {
	Schema          string           `json:"schema"`
	Valid           bool             `json:"valid"`
	Subject         string           `json:"subject,omitempty"`
	Path            string           `json:"path,omitempty"`
	Staged          bool             `json:"staged,omitempty"`
	DocumentCount   int              `json:"document_count"`
	Issues          []docsCheckIssue `json:"issues"`
	Baselined       int              `json:"baselined_files"`
	BaselinedIssues int              `json:"baselined_issues"`
	BaselineClean   int              `json:"baseline_clean"`
	Stale           []string         `json:"stale"`
	Long            []string         `json:"long"`
}

// docsCheckFailure carries a normal validation exit without asking main to
// print a second error after the already-rendered human or JSON report.
type docsCheckFailure struct {
	Count int
}

func (e *docsCheckFailure) Error() string {
	return fmt.Sprintf("documentation check found %d issue%s", e.Count, plural(e.Count))
}

// docsCheckCmd is the documentation lint behind `tusker check --only docs`.
// Errors fail; files in the baseline are counted, not reported; stale and
// long documents are warnings with counts. --staged lints the staged snapshot
// and fails only on errors HEAD does not have.
func docsCheckCmd(args Args) error {
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	repoRoot := v7RepoRoot(vaultPath)
	cfg, err := docgraph.LoadConfig(repoRoot)
	if err != nil {
		return tuskerError(errorConfigInvalid, err.Error())
	}
	staged := args.Bool("staged")
	initBaseline, updateBaseline := args.Bool("init-baseline"), args.Bool("update-baseline")
	wholeTree, hasPath := initBaseline || updateBaseline || staged, strings.TrimSpace(positionalPhrase(args)) != ""
	if wholeTree && (hasPath || (staged && (initBaseline || updateBaseline))) {
		return tuskerError(errorInvalidArg, "--staged, --init-baseline and --update-baseline lint the whole tree; drop the path or --staged")
	}
	result := docsCheckResult{Schema: "tusker.docs-check/v2", Staged: staged, Issues: []docsCheckIssue{}, Stale: []string{}, Long: []string{}}
	var only []string
	if ref := strings.TrimSpace(positionalPhrase(args)); ref != "" {
		if result.Path, result.Subject, err = docsCheckTarget(repoRoot, ref); err != nil {
			return err
		}
		only = []string{result.Path}
	}
	var report docgraph.LintReport
	if staged {
		report, err = docgraph.LintStaged(repoRoot)
	} else {
		report, err = docgraph.Lint(repoRoot, cfg, only)
	}
	if err != nil {
		return err
	}
	if initBaseline || updateBaseline {
		if err := docgraph.WriteBaseline(repoRoot, cfg, report.Violating, initBaseline); err != nil {
			return tuskerError(errorInvalidTransition, err.Error())
		}
		if report, err = docgraph.Lint(repoRoot, cfg, only); err != nil {
			return err
		}
		if !args.Bool("json") {
			fmt.Printf("Baseline %s written: %d files.\n", cfg.Baseline, report.Baselined)
		}
	}
	result.DocumentCount = report.Documents
	result.Baselined, result.BaselinedIssues, result.BaselineClean = report.Baselined, report.BaselinedIssues, len(report.BaselineClean)
	result.Long = append(result.Long, report.Long...)
	for _, issue := range report.Errors {
		result.Issues = append(result.Issues, docsCheckIssue{Code: issue.Code, Path: issue.Path, Message: issue.Message, Repair: docsRepairHint(issue.Code)})
	}
	var stale []docgraph.FreshnessRecord
	if only == nil && !staged {
		records, err := docgraph.DocsFreshness(repoRoot)
		if err != nil {
			return err
		}
		for _, record := range records {
			if record.Stale {
				stale = append(stale, record)
				result.Stale = append(result.Stale, record.Document.Path)
			}
		}
	}
	result.Valid = len(result.Issues) == 0
	failed := !result.Valid || (args.Bool("strict") && len(result.Stale) > 0)
	if args.Bool("json") {
		emitJSON(result)
	} else if c := activeCheckCollector; c != nil {
		for _, issue := range result.Issues {
			c.add("error", Issue{Code: issue.Code, Message: issue.Message, Path: issue.Path, Hint: issue.Repair})
		}
		c.docsLinted, c.staged = true, staged
		c.baselined, c.baselinedMore, c.baselineClean = result.Baselined, result.BaselinedIssues, result.BaselineClean
		for _, record := range stale {
			c.stale = append(c.stale, docsStaleLine(record))
		}
		for _, path := range result.Long {
			c.long = append(c.long, fmt.Sprintf("%s is over %d lines", path, docgraph.LongDocumentLines))
		}
	} else {
		for _, issue := range result.Issues {
			fmt.Printf("[%s] %s: %s\n  repair: %s\n", issue.Code, issue.Path, issue.Message, issue.Repair)
		}
		if args.Bool("stale") || args.Bool("strict") {
			for _, record := range stale {
				fmt.Println("stale: " + docsStaleLine(record))
			}
		}
		for _, path := range result.Long {
			fmt.Printf("long: %s is over %d lines\n", path, docgraph.LongDocumentLines)
		}
		fmt.Println(docsCheckSummary(result))
		if len(stale) > 0 && !args.Bool("stale") && !args.Bool("strict") {
			fmt.Println("more: tusker check --only docs --stale lists the stale docs")
		}
	}
	if failed {
		count := len(result.Issues)
		if args.Bool("strict") {
			count += len(result.Stale)
		}
		return &docsCheckFailure{Count: count}
	}
	return nil
}

// docsStaleLine is one stale document: its path and subject, how many commits
// touched what it describes, and the verified stamp with an 8-hex commit.
func docsStaleLine(record docgraph.FreshnessRecord) string {
	return shortSHAs(fmt.Sprintf("%s (%s): %d commits touched its describes since %s", record.Document.Path, record.Document.Subject, record.TouchingCommits, record.Document.LastVerified))
}

// docsCheckSummary is the one honest line: `docs: 0 errors, 13 stale, 2 long`.
func docsCheckSummary(result docsCheckResult) string {
	line := fmt.Sprintf("docs: %d error%s", len(result.Issues), plural(len(result.Issues)))
	if result.Baselined > 0 {
		line += fmt.Sprintf(" (%d baselined file%s with %d more)", result.Baselined, plural(result.Baselined), result.BaselinedIssues)
	}
	if !result.Staged && result.Path == "" {
		line += fmt.Sprintf(", %d stale", len(result.Stale))
	}
	line += fmt.Sprintf(", %d long", len(result.Long))
	if result.BaselineClean > 0 {
		line += fmt.Sprintf("; %d baseline entr%s now clean, run --update-baseline", result.BaselineClean, map[bool]string{true: "y", false: "ies"}[result.BaselineClean == 1])
	}
	return line
}

// docsCheckTarget resolves a subject or path argument to the one file to lint.
func docsCheckTarget(repoRoot, ref string) (string, string, error) {
	if strings.Contains(ref, "/") || strings.HasSuffix(strings.ToLower(ref), ".md") {
		clean, pathErr := docgraph.NormalizeManagedPath(ref)
		if pathErr != nil {
			return "", "", docsDiscoveryError(pathErr)
		}
		// A regular file with a broken header cannot resolve as a document
		// but is still lintable; symlinks and escapes fail in the resolver.
		if info, statErr := os.Lstat(filepath.Join(repoRoot, filepath.FromSlash(clean))); statErr == nil && info.Mode().IsRegular() {
			_, _, doc, _, _, resolveErr := docsResolveDocument(repoRoot, ref, false)
			if resolveErr != nil {
				return clean, "", nil
			}
			return doc.Path, doc.Subject, nil
		}
	}
	_, _, doc, _, _, resolveErr := docsResolveDocument(repoRoot, ref, false)
	if resolveErr != nil {
		return "", "", docsDiscoveryError(resolveErr)
	}
	return doc.Path, doc.Subject, nil
}

func docsRepairHint(code string) string {
	switch code {
	case "DOC_REQUIRED_FIELD_MISSING":
		return "add the required front-matter field, then run `tusker check --only docs <path>`"
	case "DOC_DUPLICATE_SUBJECT":
		return "keep one subject as the current document and supersede or rename the duplicate"
	case "DOC_TOMBSTONE_SUCCESSOR_MISSING", "DOC_TOMBSTONE_SUCCESSOR_NOT_FOUND":
		return "set superseded_by to an existing current document subject"
	case "DOC_LINK_DANGLING":
		return "fix the managed link or remove the reference; use a source/report path for non-document material"
	case "DOC_DESCRIBES_DEAD":
		return "point describes at an existing path or glob, or remove the stale entry"
	case "DOC_CODE_PATH_DEAD":
		return "fix the path to an existing file, or add `<!-- docs-check: ignore-path <path> -->` if it is not a repository path"
	case "DOC_VERSIONED_FILENAME":
		return "update the existing subject in place or create an explicit superseded signpost"
	case "DOC_HEADER_MISSING", "DOC_HEADER_PARSE_ERROR":
		return "repair the YAML front matter, then rerun this check"
	case "DOC_SCRATCH_LINK":
		return "scratch is disposable; move the artifact into an evidence doc's raw folder or object storage and link that"
	case "DOC_BASELINE_GROWN", "DOC_BASELINE_MOVED":
		return "keep the baseline where HEAD has it and only remove entries; fix the file instead of exempting it"
	case "DOCS_MAP_STALE":
		return "run `tusker docs map --staged` before a commit (it renders from the staged docs and stages the maps), or `tusker docs map` to refresh the working tree"
	case "DOC_OUTSIDE_HOME":
		return "move the file under docs/system/<domain>/ with front matter, delete it, or allow it in .tusker/docs.yaml"
	case "DOC_DOMAIN_INVALID":
		return "set domain to the folder the file sits in, from the configured list in .tusker/docs.yaml"
	case "DOC_TOPICS_INVALID":
		return "use one to three topics from the closed list in .tusker/docs.yaml"
	case "DOC_SUBJECT_FILENAME":
		return "rename the file to <subject>.md or fix the subject (a findings page is <domain>-findings)"
	case "DOC_EVIDENCE_UNLINKED":
		return "add a row naming this evidence subject to its domain's findings.md in the same commit"
	case "DOC_RAW_ORPHAN":
		return "name the folder in an evidence document's raw field, or delete it"
	case "DOC_RAW_TOO_LARGE":
		return "move the raw data to object storage and put its key in raw"
	case "DOC_KIND_INVALID", "DOC_LIFECYCLE_INVALID":
		return "use kind doc|decision|proposal|evidence with a status valid for that kind"
	case "DOC_HEADER_TYPE_INVALID":
		return "use strings or lists of strings for the declared header field, then rerun this check"
	default:
		return "inspect the document and rerun `tusker check --only docs` after the repair"
	}
}
