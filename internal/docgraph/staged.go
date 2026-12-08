package docgraph

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// LintStaged lints the staged snapshot as a whole tree and fails only on
// errors HEAD's snapshot does not have (long documents too are only the new
// ones), so deletions and renames are judged
// by their effect on the whole tree. It also fails when the commit adds a path
// to the baseline or moves the baseline, and, when the commit changes managed
// docs, when the staged docs map differs from one rendered from staged docs.
func LintStaged(repoRoot string) (LintReport, error) {
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return LintReport{}, err
	}
	tmp, err := os.MkdirTemp("", "tusker-docs-staged-")
	if err != nil {
		return LintReport{}, err
	}
	defer os.RemoveAll(tmp)
	headDir, stagedDir := filepath.Join(tmp, "head"), filepath.Join(tmp, "staged")
	headFiles, headCfg, err := materializeSnapshot(root, headDir, filepath.Join(tmp, "head.index"))
	if err != nil {
		return LintReport{}, err
	}
	stagedFiles, stagedCfg, err := materializeSnapshot(root, stagedDir, "")
	if err != nil {
		return LintReport{}, err
	}
	headBaseline, headHasBaseline, err := ReadBaseline(headDir, headCfg)
	if err != nil {
		return LintReport{}, err
	}
	baseline, _, err := ReadBaseline(stagedDir, stagedCfg)
	if err != nil {
		return LintReport{}, err
	}

	var errs []Issue
	if headHasBaseline {
		// The baseline may only shrink through a commit, and only paths that
		// exist at HEAD stay exempt.
		if stagedCfg.Baseline != headCfg.Baseline {
			errs = append(errs, Issue{Code: "DOC_BASELINE_MOVED", Path: DocsConfigRelPath,
				Message: fmt.Sprintf("baseline moved from %s to %s; a commit may not repoint the baseline", headCfg.Baseline, stagedCfg.Baseline)})
		}
		exempt := map[string]bool{}
		for path := range baseline {
			atHead, listed := headBaseline[path]
			if !listed {
				errs = append(errs, Issue{Code: "DOC_BASELINE_GROWN", Path: path,
					Message: "added to the baseline " + stagedCfg.Baseline + "; the baseline may only shrink, so fix the file instead"})
				continue
			}
			exempt[path] = atHead
		}
		baseline = exempt
	}

	headReport, err := lintTree(headDir, headCfg, headFiles, fileSetExists(headFiles), headBaseline, nil)
	if err != nil {
		return LintReport{}, err
	}
	report, err := lintTree(stagedDir, stagedCfg, stagedFiles, fileSetExists(stagedFiles), baseline, nil)
	if err != nil {
		return LintReport{}, err
	}
	known := map[string]bool{}
	for _, issue := range headReport.Errors {
		known[issue.Code+"\x00"+issue.Path+"\x00"+issue.Message] = true
	}
	for _, issue := range report.Errors {
		if !known[issue.Code+"\x00"+issue.Path+"\x00"+issue.Message] {
			errs = append(errs, issue)
		}
	}

	changed, err := stagedDocsChanged(root)
	if err != nil {
		return LintReport{}, err
	}
	if changed {
		maps, err := MapFiles(stagedDir)
		if err != nil {
			return LintReport{}, err
		}
		stale, err := MapIssues(stagedDir, maps)
		if err != nil {
			return LintReport{}, err
		}
		for _, issue := range stale {
			issue.Message = "the staged docs map does not match the staged docs; run `tusker docs map` and stage the map files"
			errs = append(errs, issue)
		}
	}
	sortIssues(errs)
	var long []string
	for _, path := range report.Long {
		if !slices.Contains(headReport.Long, path) {
			long = append(long, path)
		}
	}
	report.Errors, report.Long, report.BaselineClean = errs, long, nil
	return report, nil
}

// materializeSnapshot writes the index (indexFile empty) or HEAD (read into
// indexFile) under dest: Markdown, the docs home, the docs config and the
// baseline. Other files are only listed; path checks use the list. It returns
// the snapshot's file list and docs config. An unborn HEAD is an empty
// snapshot.
func materializeSnapshot(repoRoot, dest, indexFile string) ([]string, Config, error) {
	var env []string
	if indexFile != "" {
		if exec.Command("git", "-C", repoRoot, "rev-parse", "--verify", "--quiet", "HEAD^{commit}").Run() != nil {
			cfg, err := LoadConfig(dest)
			return []string{}, cfg, err
		}
		env = append(os.Environ(), "GIT_INDEX_FILE="+indexFile)
		if _, err := gitIn(repoRoot, env, "", "read-tree", "HEAD"); err != nil {
			return nil, Config{}, err
		}
	}
	out, err := gitIn(repoRoot, env, "", "ls-files", "-z", "-s")
	if err != nil {
		return nil, Config{}, err
	}
	files := []string{}
	var content []string
	for _, entry := range splitNUL(out) {
		meta, rel, ok := strings.Cut(entry, "\t")
		if !ok || (len(files) > 0 && files[len(files)-1] == rel) {
			continue
		}
		files = append(files, rel)
		if mode, _, _ := strings.Cut(meta, " "); (mode == "100644" || mode == "100755") && snapshotNeedsContent(rel) {
			content = append(content, rel)
		}
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return nil, Config{}, err
	}
	if err := checkoutIndex(repoRoot, env, dest, content); err != nil {
		return nil, Config{}, err
	}
	cfg, err := LoadConfig(dest)
	if err != nil {
		return nil, Config{}, err
	}
	// A baseline outside the default content set is fetched on its own.
	if !snapshotNeedsContent(cfg.Baseline) && slices.Contains(files, cfg.Baseline) {
		if err := checkoutIndex(repoRoot, env, dest, []string{cfg.Baseline}); err != nil {
			return nil, Config{}, err
		}
	}
	return files, cfg, nil
}

func snapshotNeedsContent(rel string) bool {
	return strings.EqualFold(path.Ext(rel), ".md") || strings.HasPrefix(rel, DocsSystemRoot+"/") ||
		rel == DocsConfigRelPath || rel == ".tusker/docs-baseline.txt"
}

func checkoutIndex(repoRoot string, env []string, dest string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	_, err := gitIn(repoRoot, env, strings.Join(paths, "\x00")+"\x00", "checkout-index", "-z", "--stdin", "--prefix="+dest+string(filepath.Separator))
	return err
}

func gitIn(repoRoot string, env []string, stdin string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repoRoot}, args...)...)
	if env != nil {
		cmd.Env = env
	}
	cmd.Stdin = strings.NewReader(stdin)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// stagedDocsChanged reports whether the index changes any managed document
// under the docs home, generated maps aside.
func stagedDocsChanged(repoRoot string) (bool, error) {
	out, err := gitIn(repoRoot, nil, "", "diff", "--cached", "--name-only", "-z", "--no-renames", "--", DocsSystemRoot)
	if err != nil {
		return false, err
	}
	for _, rel := range splitNUL(out) {
		if matched, _ := path.Match(DocsSystemRoot+"/*/INDEX.md", rel); matched || rel == IndexRelPath {
			continue
		}
		if strings.EqualFold(path.Ext(rel), ".md") {
			return true, nil
		}
	}
	return false, nil
}
