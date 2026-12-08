package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"tusker/internal/docgraph"
)

// tusker verify: a fresh agent reads a closed task, the commits that name
// it, and the code on main, and returns a verdict. done never waits for it;
// the verdict lands afterwards. accept marks the task verified, rework opens
// one follow-up task whose acceptance rows are the verifier's missing list,
// and escalate opens a non-blocking decision gate for the owner. The original
// task stays done in every case.
//
// Records: the task file gets a compact `## Verifier` section and
// verify_verdict/verify_at/verify_followup fields (committed with the task).
// The verifier's input and full transcript go to .tusker/verify/<ID>/, which
// gc never touches and the vault .gitignore excludes: a transcript is
// 150-300 KB of mostly code the repo already holds, so it stays on the
// machine for auditing the verifier while the verdict itself travels in git.

//go:embed verify_prompt.md
var verifyPrompt string

const (
	verifyActor          = "agent:tusker-verify"
	verifyDefaultTimeout = 15 * time.Minute
	verifyDefaultJobs    = 2
	verifyPendingLimit   = 5
	// A rework task whose own chain of reworks would grow past this depth is
	// escalated instead: the contract, not the agent, is probably the problem.
	verifyMaxReworkDepth = 2
)

// The default verifier is Claude Sonnet on the subscription, read-only tools.
var verifyDefaultCommand = []string{
	"claude", "-p", "--model", "sonnet", "--output-format", "stream-json", "--verbose",
	"--allowedTools", "Read", "Grep", "Glob", "Bash(git show:*)", "Bash(git log:*)", "Bash(git diff:*)",
	"Bash(tusker docs find:*)", "Bash(tusker show:*)", "Bash(rg:*)", "Bash(ls:*)",
}

type verifyConfig struct {
	Command []string
	Timeout time.Duration
	Jobs    int
	OnDone  string
}

type verifyRow struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	ProofQuality string `json:"proof_quality"`
	Why          string `json:"why"`
}

type verifyVerdict struct {
	Task       string      `json:"task"`
	Verdict    string      `json:"verdict"`
	Rows       []verifyRow `json:"rows"`
	Missing    []string    `json:"missing"`
	Question   string      `json:"question"`
	Confidence string      `json:"confidence"`
	// RulingsChecked names the decisions the verifier weighed; an
	// escalation must list them.
	RulingsChecked []string `json:"rulings_checked"`
	// supplied are the rulings verifyInput put in front of the verifier.
	supplied []string
}

type verifyOptions struct {
	Vault      string
	Repo       string
	Config     verifyConfig
	DryRun     bool
	Verbose    bool
	Transcript string // replay a recorded verifier output instead of running one
}

func verifyCmd(args Args) error {
	vault, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	cfg, err := loadVerifyConfig(vault)
	if err != nil {
		return err
	}
	if raw := strings.TrimSpace(args.String("jobs")); raw != "" {
		if cfg.Jobs, err = strconv.Atoi(raw); err != nil || cfg.Jobs < 1 {
			return tuskerError(errorInvalidArg, "--jobs must be a positive number")
		}
	}
	if raw := strings.TrimSpace(args.String("timeout")); raw != "" {
		if cfg.Timeout, err = parseVerifyTimeout(raw); err != nil {
			return err
		}
	}
	opts := verifyOptions{Vault: vault, Repo: v7RepoRoot(vault), Config: cfg, DryRun: args.Bool("dry-run"), Verbose: args.Bool("verbose"), Transcript: strings.TrimSpace(args.String("transcript"))}
	ids, err := verifyCandidates(vault, args)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		if args.Bool("pending") || args.String("since") != "" {
			fmt.Println("nothing to verify")
			return nil
		}
		return tuskerError(errorMissingArg, "tusker verify needs task IDs, --pending, or --since <git-ref>")
	}
	if opts.Transcript != "" && len(ids) != 1 {
		return tuskerError(errorInvalidArg, "--transcript replays one task's verifier output; name exactly one task")
	}
	return runVerify(opts, ids)
}

// verifyCandidates: explicit IDs as given; --pending and --since add closed
// tasks without a verdict, newest close first.
func verifyCandidates(vault string, args Args) ([]string, error) {
	ids := strings.Fields(strings.ToUpper(args.String("_pos")))
	pending, since := args.Bool("pending"), strings.TrimSpace(args.String("since"))
	if !pending && since == "" {
		return uniqueStringsPreserveOrder(ids), nil
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		return nil, err
	}
	var inRange map[string]bool
	if since != "" {
		out, err := gitOutputTrim(v7RepoRoot(vault), "rev-list", since+"..HEAD")
		if err != nil {
			return nil, tuskerError(errorInvalidArg, "cannot list commits since "+since+": "+err.Error())
		}
		inRange = map[string]bool{}
		for _, sha := range strings.Fields(out) {
			inRange[sha] = true
		}
	}
	type closed struct{ id, at string }
	var found []closed
	for id, task := range idx.Tasks {
		if thinStatus(task) != "done" || stringField(task.Data, "verify_verdict") != "" {
			continue
		}
		if inRange != nil && !inRange[stringField(task.Data, "closed_commit")] {
			continue
		}
		found = append(found, closed{id, stringField(task.Data, "closed_at")})
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].at != found[j].at {
			return found[i].at > found[j].at
		}
		return found[i].id < found[j].id
	})
	limit := verifyPendingLimit
	if raw := strings.TrimSpace(args.String("limit")); raw != "" {
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 {
			return nil, tuskerError(errorInvalidArg, "--limit must be a positive number")
		}
	}
	for i := 0; i < len(found) && i < limit; i++ {
		ids = append(ids, found[i].id)
	}
	return uniqueStringsPreserveOrder(ids), nil
}

func runVerify(opts verifyOptions, ids []string) error {
	var (
		wg     sync.WaitGroup
		record sync.Mutex // one task's records at a time: IDs and files stay consistent
		failed []string
	)
	slots := make(chan struct{}, opts.Config.Jobs)
	for _, id := range ids {
		wg.Add(1)
		slots <- struct{}{}
		go func(id string) {
			defer wg.Done()
			defer func() { <-slots }()
			verdict, transcript, err := verifyOne(opts, id)
			record.Lock()
			defer record.Unlock()
			if err == nil {
				var line, detail string
				line, detail, err = recordVerifyVerdict(opts, id, verdict, transcript)
				if err == nil {
					fmt.Println(line)
					if detail != "" && (opts.DryRun || opts.Verbose) {
						fmt.Println(detail)
					}
					return
				}
			}
			var skip verifySkip
			if errors.As(err, &skip) {
				fmt.Printf("%s skipped: %s\n", id, skip.reason)
				return
			}
			fmt.Printf("%s failed: %s\n", id, err)
			failed = append(failed, id)
		}(id)
	}
	wg.Wait()
	if len(failed) > 0 {
		return afterResultEmitted(tuskerError(errorInvalidArg, "not verified: "+strings.Join(failed, ", ")))
	}
	return nil
}

type verifySkip struct{ reason string }

func (s verifySkip) Error() string { return s.reason }

// verifyOne runs the verifier on one closed task and returns its verdict and
// where its transcript is kept.
func verifyOne(opts verifyOptions, id string) (verifyVerdict, string, error) {
	task, err := resolveV7Note(opts.Vault, id, "task")
	if err != nil {
		return verifyVerdict{}, "", err
	}
	if status := thinStatus(task); status != "done" {
		return verifyVerdict{}, "", verifySkip{"status is " + fallback(status, "unset") + ", not done"}
	}
	dir := filepath.Join(opts.Vault, "verify", id)
	if opts.DryRun {
		if dir, err = os.MkdirTemp("", "tusker-verify-"+id+"-"); err != nil {
			return verifyVerdict{}, "", err
		}
	} else if err := ensureDir(dir); err != nil {
		return verifyVerdict{}, "", err
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	transcript := filepath.Join(dir, stamp+".jsonl")
	var output []byte
	if opts.Transcript != "" {
		if output, err = os.ReadFile(opts.Transcript); err != nil {
			return verifyVerdict{}, "", err
		}
		if err := os.WriteFile(transcript, output, 0o644); err != nil {
			return verifyVerdict{}, "", err
		}
		if input, err := os.ReadFile(strings.TrimSuffix(opts.Transcript, ".jsonl") + ".input.txt"); err == nil {
			_ = os.WriteFile(filepath.Join(dir, stamp+".input.txt"), input, 0o644)
		}
	} else {
		input, supplied, err := verifyInput(opts.Vault, opts.Repo, task)
		if err != nil {
			return verifyVerdict{}, "", err
		}
		if err := os.WriteFile(filepath.Join(dir, stamp+".input.txt"), []byte(input), 0o644); err != nil {
			return verifyVerdict{}, "", err
		}
		if output, err = runVerifier(opts.Config, opts.Repo, verifyPrompt+"\n---\n\n"+input, transcript, filepath.Join(dir, stamp+".stderr")); err != nil {
			return verifyVerdict{}, transcript, fmt.Errorf("%w (transcript %s)", err, verifyDisplayPath(opts.Repo, transcript))
		}
		return verifyParse(opts, output, transcript, supplied)
	}
	return verifyParse(opts, output, transcript, nil)
}

func verifyParse(opts verifyOptions, output []byte, transcript string, supplied []string) (verifyVerdict, string, error) {
	verdict, ok := extractVerifyVerdict(output)
	if !ok {
		return verifyVerdict{}, transcript, fmt.Errorf("no verdict JSON in the verifier output (transcript %s)", verifyDisplayPath(opts.Repo, transcript))
	}
	verdict.supplied = supplied
	return verdict, transcript, nil
}

// verifyInput is what the verifier reads: the task file as `tusker show
// --full` prints it (minus an earlier verdict, so each run judges afresh),
// the commits whose message names the task, closed_commit, the rulings that
// govern it, and the open tasks that may already track a gap. Without the
// rulings the pilot escalated gaps a decision had already settled. It returns
// the subjects of the rulings it supplied.
func verifyInput(vault, repo string, task Note) (string, []string, error) {
	raw, err := readText(task.AbsolutePath)
	if err != nil {
		return "", nil, err
	}
	id := stringField(task.Data, "id")
	commits, err := gitOutputTrim(repo, "log", "--extended-regexp", "--grep="+id+"([^0-9]|$)", "--format=%h %ad %s", "--date=short")
	if err != nil {
		return "", nil, fmt.Errorf("git log for %s: %w", id, err)
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(stripVerifierSection(raw), "\n"))
	b.WriteString("\n\n## Commits mentioning " + id + "\n")
	if commits != "" {
		b.WriteString(commits + "\n")
	}
	b.WriteString("closed_commit: " + stringField(task.Data, "closed_commit") + "\n")
	rulings, supplied := verifyRulings(repo, task)
	b.WriteString(rulings)
	if idx, err := loadV7Index(vault); err == nil {
		b.WriteString(verifyOpenTasks(idx, task))
	}
	return b.String(), supplied, nil
}

const (
	verifyRulingDocs  = 3    // accepted decisions found from the title, beyond spec_refs
	verifyRulingChars = 6000 // per document
)

// verifyRulings renders the task's spec_refs (found by subject when the path
// moved) and the top accepted decisions `tusker docs find` returns for the
// task title. A decision contributes its rules sections when it has them.
func verifyRulings(repo string, task Note) (string, []string) {
	corpus, _, err := docgraph.LoadRepository(repo)
	if err != nil {
		return "", nil
	}
	bySubject, byPath := map[string]docgraph.Document{}, map[string]docgraph.Document{}
	for _, doc := range corpus.Documents {
		bySubject[strings.ToLower(doc.Subject)] = doc
		byPath[filepath.ToSlash(doc.Path)] = doc
	}
	var docs []docgraph.Document
	seen := map[string]bool{}
	add := func(doc docgraph.Document) {
		if key := strings.ToLower(doc.Subject + "|" + doc.Path); !seen[key] {
			seen[key] = true
			docs = append(docs, doc)
		}
	}
	var missingRefs []string
	for _, ref := range normalizeList(task.Data["spec_refs"]) {
		ref = filepath.ToSlash(strings.TrimPrefix(ref, "./"))
		if doc, ok := byPath[ref]; ok {
			add(doc)
		} else if doc, ok := bySubject[strings.ToLower(strings.TrimSuffix(filepath.Base(ref), ".md"))]; ok {
			add(doc)
		} else if body, err := readText(filepath.Join(repo, ref)); err == nil {
			add(docgraph.Document{Path: ref, Subject: strings.TrimSuffix(filepath.Base(ref), ".md"), Body: body})
		} else {
			missingRefs = append(missingRefs, ref)
		}
	}
	found := docgraph.Find(corpus, verifyQuery(stringField(task.Data, "title")), docgraph.FindOptions{Kind: "decision", Status: "accepted", AnyTerm: true, Limit: verifyRulingDocs + len(docs)})
	extra := 0
	for _, match := range found.Matches {
		doc, ok := byPath[filepath.ToSlash(match.Path)]
		if !ok || seen[strings.ToLower(doc.Subject+"|"+doc.Path)] || extra == verifyRulingDocs {
			continue
		}
		add(doc)
		extra++
	}
	if len(docs) == 0 && len(missingRefs) == 0 {
		return "", nil
	}
	var b strings.Builder
	var subjects []string
	b.WriteString("\n## Rulings and specs that govern this task\n")
	b.WriteString("The ticket's spec_refs and the closest accepted decisions (rules sections when the doc has them; read the path for the rest).\n")
	for _, ref := range missingRefs {
		b.WriteString("\nspec_ref " + ref + " is not in the repo; search with `tusker docs find`.\n")
	}
	for _, doc := range docs {
		subjects = append(subjects, doc.Subject)
		fmt.Fprintf(&b, "\n### %s (%s, %s) %s\n\n%s\n", doc.Subject, fallback(string(doc.Kind), "doc"), fallback(doc.Status, "no status"), doc.Path, verifyRulingText(doc.Body))
	}
	return b.String(), subjects
}

// verifyQuery keeps the title's content words: docs find ranks by every term.
func verifyQuery(title string) string {
	stop := map[string]bool{"the": true, "and": true, "for": true, "are": true, "not": true, "from": true, "with": true, "into": true, "its": true, "every": true, "one": true, "that": true, "this": true, "of": true, "a": true, "an": true, "to": true, "in": true, "on": true, "is": true}
	var terms []string
	for _, word := range strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) {
		if len(word) > 2 && !stop[word] {
			terms = append(terms, word)
		}
	}
	return strings.Join(terms, " ")
}

// verifyRulingText returns the doc's rule and decision sections (including
// "what this does not decide") when it has any, else the whole body, capped.
func verifyRulingText(body string) string {
	var picked []string
	lines := strings.Split(body, "\n")
	for i := 0; i < len(lines); i++ {
		heading := strings.ToLower(strings.TrimSpace(lines[i]))
		if !strings.HasPrefix(heading, "## ") || !(strings.Contains(heading, "rule") || strings.Contains(heading, "decision") || strings.Contains(heading, "ruling") || strings.Contains(heading, "decide")) {
			continue
		}
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			if strings.HasPrefix(lines[j], "## ") || strings.HasPrefix(lines[j], "# ") {
				end = j
				break
			}
		}
		picked = append(picked, strings.Join(lines[i:end], "\n"))
		i = end - 1
	}
	text := strings.TrimSpace(body)
	if len(picked) > 0 {
		text = strings.TrimSpace(strings.Join(picked, "\n\n"))
	}
	if len(text) > verifyRulingChars {
		text = strings.TrimSpace(text[:verifyRulingChars]) + "\n[truncated]"
	}
	return text
}

// verifyOpenTasks lists open tasks that may already track a gap: the task's
// dependencies, tasks that name it, and the rest of its epic.
func verifyOpenTasks(idx v7Index, task Note) string {
	id := stringField(task.Data, "id")
	epic := fallback(stringField(task.Data, "epic"), v7EpicFromTaskID(id))
	deps := map[string]bool{}
	for _, dep := range normalizeList(task.Data["dependencies"]) {
		deps[strings.SplitN(dep, ":", 2)[0]] = true
	}
	var first, rest []string
	for _, other := range sortedV7Tasks(idx) {
		otherID := stringField(other.Data, "id")
		if otherID == id || v7TaskTerminal(other) {
			continue
		}
		line := fmt.Sprintf("- %s (%s) %s", otherID, thinStatus(other), stringField(other.Data, "title"))
		switch {
		case deps[otherID] || strings.Contains(other.Body, id) || stringField(other.Data, "rework_of") == id:
			first = append(first, line)
		case stringField(other.Data, "epic") == epic || v7EpicFromTaskID(otherID) == epic:
			rest = append(rest, line)
		}
	}
	lines := append(first, rest...)
	if len(lines) == 0 {
		return ""
	}
	if len(lines) > 40 {
		lines = append(lines[:40], fmt.Sprintf("- ... %d more open tasks in %s (tusker list %s)", len(lines)-40, epic, epic))
	}
	return "\n## Open tasks that may already track a gap\nDependencies and tasks naming " + id + " first, then the rest of " + epic + ".\n" + strings.Join(lines, "\n") + "\n"
}

// runVerifier pipes the prompt and input to the configured command in the
// repo root, keeps stdout as the transcript, and kills the whole process
// group at the timeout.
func runVerifier(cfg verifyConfig, repo, stdin, transcriptPath, stderrPath string) ([]byte, error) {
	argv := append([]string{resolveVerifyBinary(cfg.Command[0])}, cfg.Command[1:]...)
	out, err := os.Create(transcriptPath)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	var stderr bytes.Buffer
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = repo
	cmd.Env = verifyChildEnv(os.Environ())
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = out, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", argv[0], err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-time.After(cfg.Timeout):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
		err = fmt.Errorf("verifier timed out after %s", cfg.Timeout)
	}
	if stderr.Len() > 0 {
		_ = os.WriteFile(stderrPath, stderr.Bytes(), 0o644)
	}
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			line, _, _ := strings.Cut(msg, "\n")
			err = fmt.Errorf("%w: %s", err, line)
		}
		return nil, err
	}
	return os.ReadFile(transcriptPath)
}

// resolveVerifyBinary finds name on PATH, skipping wrapper shim directories
// (a terminal's agent shim hung `claude -p` for ten minutes at 0% CPU) and
// falling back to the plain lookup when only a shim exists.
func resolveVerifyBinary(name string) string {
	if strings.ContainsRune(name, filepath.Separator) {
		return name
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || strings.Contains(strings.ToLower(dir), "shim") {
			continue
		}
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate
		}
	}
	if found, err := exec.LookPath(name); err == nil {
		return found
	}
	return name
}

// verifyChildEnv drops API keys so the verifier runs on the subscription, and
// the marker that makes a nested claude think it is inside a session.
func verifyChildEnv(env []string) []string {
	out := env[:0:0]
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "CLAUDECODE":
			continue
		}
		out = append(out, kv)
	}
	return out
}

// extractVerifyVerdict finds the verifier's final verdict object. It reads a
// JSON event stream from the end (claude stream-json, codex --json) and
// looks inside each event's strings; plain text output is scanned directly.
// Prose around the object is ignored.
func extractVerifyVerdict(output []byte) (verifyVerdict, bool) {
	lines := bytes.Split(output, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var value any
		if json.Unmarshal(line, &value) != nil {
			continue
		}
		if verdict, ok := verdictFromValue(value); ok {
			return verdict, true
		}
	}
	return verdictFromText(string(output))
}

func verdictFromValue(value any) (verifyVerdict, bool) {
	switch v := value.(type) {
	case map[string]any:
		if _, ok := v["verdict"]; ok {
			if raw, err := json.Marshal(v); err == nil {
				var verdict verifyVerdict
				if json.Unmarshal(raw, &verdict) == nil && verdict.valid() {
					return verdict, true
				}
			}
		}
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if verdict, ok := verdictFromValue(v[key]); ok {
				return verdict, true
			}
		}
	case []any:
		for i := len(v) - 1; i >= 0; i-- {
			if verdict, ok := verdictFromValue(v[i]); ok {
				return verdict, true
			}
		}
	case string:
		if strings.Contains(v, `"verdict"`) {
			return verdictFromText(v)
		}
	}
	return verifyVerdict{}, false
}

// verdictFromText decodes from each '{', last first, and keeps the first
// complete object that is a valid verdict.
func verdictFromText(text string) (verifyVerdict, bool) {
	for end := len(text); end > 0; {
		start := strings.LastIndexByte(text[:end], '{')
		if start < 0 {
			break
		}
		var verdict verifyVerdict
		if json.NewDecoder(strings.NewReader(text[start:])).Decode(&verdict) == nil && verdict.valid() {
			return verdict, true
		}
		end = start
	}
	return verifyVerdict{}, false
}

func (v verifyVerdict) valid() bool {
	switch v.Verdict {
	case "accept", "rework", "escalate":
		return strings.TrimSpace(v.Task) != ""
	}
	return false
}

// recordVerifyVerdict applies the outcome and writes the verdict into the
// task. It returns the one-line summary and, for --dry-run/--verbose, what
// was (or would be) written.
func recordVerifyVerdict(opts verifyOptions, id string, verdict verifyVerdict, transcript string) (string, string, error) {
	idx, err := loadV7Index(opts.Vault)
	if err != nil {
		return "", "", err
	}
	task, ok := idx.Tasks[id]
	if !ok {
		return "", "", fmt.Errorf("task not found")
	}
	if !strings.EqualFold(strings.TrimSpace(verdict.Task), id) {
		return "", "", fmt.Errorf("verifier answered for %q, not %s (transcript %s)", verdict.Task, id, verifyDisplayPath(opts.Repo, transcript))
	}
	outcome, note := verdict.Verdict, ""
	missing := verifyMissingItems(verdict)
	if outcome == "rework" {
		if depth := verifyReworkDepth(idx, id); depth+1 > verifyMaxReworkDepth {
			outcome = "escalate"
			note = fmt.Sprintf("rework chain of %s is %d deep", verifyChainRoot(idx, id), depth)
			if strings.TrimSpace(verdict.Question) == "" {
				verdict.Question = fmt.Sprintf("%s has been reworked %d times and still falls short (%s); keep reworking, change the contract, or drop it?", verifyChainRoot(idx, id), depth, firstOr(missing, "see its verifier notes"))
			}
		}
	}
	var (
		line, detail, followup string
		prefix                 = id + " " + outcome
	)
	if opts.DryRun {
		prefix += " (dry run)"
	}
	switch outcome {
	case "accept":
		line = prefix
	case "rework":
		body := verifyReworkBody(id, task, missing, verdict)
		followup, err = createVerifyRework(opts, idx, id, task, body)
		if err != nil {
			return "", "", err
		}
		line = fmt.Sprintf("%s → %s (%d missing)", prefix, followup, len(missing))
		detail = "--- rework task " + followup + "\n" + body
	case "escalate":
		question := verifyOneLine(fallback(verdict.Question, "The verifier could not settle "+id+": "+firstOr(missing, "see its verifier notes")+". How should it proceed?"))
		followup, err = createVerifyGate(opts, id, question, verifyRulingsChecked(verdict))
		if err != nil {
			return "", "", err
		}
		line = fmt.Sprintf("%s → %s: %s", prefix, followup, question)
		if note != "" {
			line = fmt.Sprintf("%s → %s (%s): %s", prefix, followup, note, question)
		}
		detail = "--- gate " + followup + " for human:" + defaultActorName() + ": " + question + "\n    rulings checked: " + verifyRulingsChecked(verdict)
	}
	now := time.Now().UTC()
	head, _ := gitOutputTrim(opts.Repo, "rev-parse", "HEAD")
	section := verifierSection(now, verdict, outcome, followup, note, shortSHA(head), verifyModel(opts.Config.Command), verifyDisplayPath(opts.Repo, transcript))
	detail = "--- " + id + " gets\n" + section + strings.TrimSuffix("\n"+detail, "\n")
	if opts.DryRun {
		return line, detail, nil
	}
	_, _, err = mutateV7DocumentLocked(task.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
		data["verify_verdict"], data["verify_at"] = outcome, now.Format(time.RFC3339)
		if followup != "" {
			data["verify_followup"] = followup
		} else {
			delete(data, "verify_followup")
		}
		data["updated_at"], data["updated_by"] = now.Format(time.RFC3339), verifyActor
		return data, upsertVerifierSection(body, section), true, nil
	})
	if err != nil {
		return "", "", err
	}
	payload := map[string]any{"verdict": outcome, "confidence": verdict.Confidence, "transcript": verifyDisplayPath(opts.Repo, transcript)}
	if followup != "" {
		payload["followup"] = followup
	}
	if err := emitV7Event(opts.Vault, id, "task", "verified", verifyActor, payload); err != nil {
		return "", "", err
	}
	return line, detail, nil
}

// verifyMissingItems is the verifier's missing list, or, when it gave none,
// one item per row it did not find delivered.
func verifyMissingItems(verdict verifyVerdict) []string {
	var items []string
	for _, item := range verdict.Missing {
		if item = verifyOneLine(item); item != "" {
			items = append(items, item)
		}
	}
	if len(items) > 0 {
		return items
	}
	for _, row := range verdict.Rows {
		if !strings.EqualFold(row.Status, "DELIVERED") {
			items = append(items, verifyOneLine(fmt.Sprintf("Deliver %s (%s): %s", row.ID, strings.ToLower(row.Status), row.Why)))
		}
	}
	return items
}

func verifyReworkBody(id string, task Note, missing []string, verdict verifyVerdict) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Intent\nThe verifier found gaps in %s (%s) after it closed at %s. Close them; its findings are below.\n\n", id, stringField(task.Data, "title"), shortSHA(stringField(task.Data, "closed_commit")))
	b.WriteString("## Acceptance\n| ID | Criterion |\n|---|---|\n")
	var ids []string
	for i, item := range missing {
		rowID := fmt.Sprintf("A%d", i+1)
		ids = append(ids, rowID)
		fmt.Fprintf(&b, "| %s | %s |\n", rowID, verifyCell(item))
	}
	b.WriteString("\n## Verification\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n")
	// The original's command checks are the closest known proof; the agent
	// replaces any that do not prove a row, and the verifier grades this task
	// in turn.
	seen := map[string]bool{}
	for _, row := range parseV7VerificationRows(task.Body) {
		if command, ok := v7VerificationCommand(row.Check); ok && command != "" && !seen[command] && len(ids) > 0 {
			seen[command] = true
			fmt.Fprintf(&b, "| %s | command: %s | pending | from %s; replace with a check that proves each row |\n", strings.Join(ids, ", "), verifyCell(command), id)
		}
	}
	// The findings travel with the ticket, so the agent never has to open
	// the original to learn what was wrong.
	var findings []string
	for _, row := range verdict.Rows {
		if !strings.EqualFold(row.Status, "DELIVERED") || strings.EqualFold(row.ProofQuality, "hollow") {
			findings = append(findings, fmt.Sprintf("- %s %s, %s proof: %s", row.ID, strings.ToLower(row.Status), fallback(row.ProofQuality, "unrated"), verifyOneLine(row.Why)))
		}
	}
	if len(findings) > 0 {
		fmt.Fprintf(&b, "\n## Verifier findings on %s\n%s\n", id, strings.Join(findings, "\n"))
	}
	return b.String()
}

func createVerifyRework(opts verifyOptions, idx v7Index, id string, task Note, body string) (string, error) {
	epic := fallback(stringField(task.Data, "epic"), v7EpicFromTaskID(id))
	title := "Rework " + id + ": " + stringField(task.Data, "title")
	if len(title) > 120 {
		title = strings.TrimSpace(title[:120])
	}
	var specs []string
	for _, ref := range normalizeList(task.Data["spec_refs"]) {
		if msg, _ := v7SpecRefError(opts.Vault, ref, idx.Decisions); msg == "" {
			specs = append(specs, ref)
		}
	}
	newID := nextSafeV7TaskID(opts.Vault, epic)
	if opts.DryRun {
		return newID, nil
	}
	bodyFile, err := os.CreateTemp("", "tusker-verify-rework-*.md")
	if err != nil {
		return "", err
	}
	defer os.Remove(bodyFile.Name())
	if _, err := bodyFile.WriteString(body); err != nil {
		bodyFile.Close()
		return "", err
	}
	bodyFile.Close()
	args := Args{
		"vault": opts.Vault, "by": verifyActor, "quiet": "true", "id": newID, "epic": epic, "title": title,
		"work-level": fallback(stringField(task.Data, "work_level"), "standard"), "body-file": bodyFile.Name(),
		"owned-paths": strings.Join(normalizeList(task.Data["owned_paths"]), ","), "spec-refs": strings.Join(specs, ","),
		"priority":    stringField(task.Data, "priority"),
		"next-action": "Close the gaps the verifier found in " + id + "; replace any check that does not prove its row, commit, then run tusker done.",
	}
	if err := newV7Task(args); err != nil {
		return "", err
	}
	created, err := resolveV7Note(opts.Vault, newID, "task")
	if err != nil {
		return "", err
	}
	_, _, err = mutateV7DocumentLocked(created.AbsolutePath, v7FrontmatterOrder["task"], func(data map[string]any, body string) (map[string]any, string, bool, error) {
		data["rework_of"] = id
		return data, body, true, nil
	})
	return newID, err
}

// createVerifyGate opens a non-blocking decision gate for the owner. It
// blocks nothing (the task is done) but lists on the human-actions dashboard.
func createVerifyGate(opts verifyOptions, id, question, rulings string) (string, error) {
	epic := v7EpicFromTaskID(id)
	gateID := fmt.Sprintf("%s-G-%s", epic, padNumber(nextV7Sequence(opts.Vault, epic, "gate")))
	if opts.DryRun {
		return gateID, nil
	}
	err := newV7Gate(Args{
		"vault": opts.Vault, "by": verifyActor, "quiet": "true", "id": gateID, "blocks": id, "kind": "decision",
		"owner": "human:" + defaultActorName(), "non-blocking": "true", "priority": "p1",
		"title":            verifyTruncate("Verifier: "+question, 80),
		"action":           question,
		"why-agent-cannot": "No ruling or open task settles it. Rulings checked: " + rulings,
		"verification":     "The ruling is recorded on this gate (tusker edit " + gateID + " --status satisfied --evidence <ruling>); then tusker verify " + id + " runs again.",
	})
	return gateID, err
}

// verifyRulingsChecked names the rulings behind an escalation: the
// verifier's own list, else the ones it was given.
func verifyRulingsChecked(verdict verifyVerdict) string {
	var names []string
	for _, name := range verdict.RulingsChecked {
		if name = verifyOneLine(name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		return strings.Join(names, ", ")
	}
	if len(verdict.supplied) > 0 {
		return strings.Join(verdict.supplied, ", ") + " (supplied; the verifier listed none)"
	}
	return "none found"
}

func verifierSection(at time.Time, verdict verifyVerdict, outcome, followup, note, head, model, transcript string) string {
	var b strings.Builder
	b.WriteString("## Verifier\n\n")
	head = fallback(head, "unknown")
	fmt.Fprintf(&b, "%s %s, confidence %s, %s at %s", at.Format("2006-01-02"), outcome, fallback(verdict.Confidence, "unstated"), fallback(model, "verifier"), head)
	if outcome != verdict.Verdict {
		fmt.Fprintf(&b, " (verifier said %s; %s)", verdict.Verdict, note)
	}
	if followup != "" {
		b.WriteString(" → " + followup)
	}
	b.WriteString("\n")
	for _, row := range verdict.Rows {
		fmt.Fprintf(&b, "- %s %s, %s proof: %s\n", row.ID, row.Status, fallback(row.ProofQuality, "unrated"), verifyOneLine(row.Why))
	}
	if items := verifyMissingItems(verifyVerdict{Missing: verdict.Missing}); len(items) > 0 {
		b.WriteString("\nMissing:\n")
		for _, item := range items {
			b.WriteString("- " + item + "\n")
		}
	}
	if q := verifyOneLine(verdict.Question); q != "" && outcome == "escalate" {
		b.WriteString("\nQuestion: " + q + "\n")
	}
	if outcome == "escalate" {
		b.WriteString("\nRulings checked: " + verifyRulingsChecked(verdict) + "\n")
	}
	b.WriteString("\nTranscript: " + transcript + "\n")
	return b.String()
}

func upsertVerifierSection(body, section string) string {
	return strings.TrimRight(stripVerifierSection(body), "\n") + "\n\n" + section
}

// stripVerifierSection removes a `## Verifier` section up to the next
// heading of level one or two.
func stripVerifierSection(text string) string {
	lines := strings.Split(text, "\n")
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "## Verifier" {
			start = i
			break
		}
	}
	if start < 0 {
		return text
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "# ") || strings.HasPrefix(lines[i], "## ") {
			end = i
			break
		}
	}
	return strings.Join(append(lines[:start:start], lines[end:]...), "\n")
}

// verifyReworkDepth counts rework_of hops from id to the task that started
// the chain.
func verifyReworkDepth(idx v7Index, id string) int {
	depth, seen := 0, map[string]bool{id: true}
	for {
		parent := stringField(idx.Tasks[id].Data, "rework_of")
		if parent == "" || seen[parent] {
			return depth
		}
		seen[parent] = true
		depth++
		id = parent
	}
}

func verifyChainRoot(idx v7Index, id string) string {
	seen := map[string]bool{id: true}
	for {
		parent := stringField(idx.Tasks[id].Data, "rework_of")
		if parent == "" || seen[parent] {
			return id
		}
		seen[parent] = true
		id = parent
	}
}

func loadVerifyConfig(vault string) (verifyConfig, error) {
	cfg := verifyConfig{Command: verifyDefaultCommand, Timeout: verifyDefaultTimeout, Jobs: verifyDefaultJobs, OnDone: "off"}
	resolved, err := resolveTuskerConfig(vault)
	if err != nil {
		return cfg, err
	}
	if value, ok := lookupConfigValue(resolved.Raw, "verify.command"); ok {
		list, isList := value.([]any)
		var command []string
		for _, item := range list {
			if s, isString := item.(string); isString && strings.TrimSpace(s) != "" {
				command = append(command, s)
			}
		}
		if !isList || len(command) == 0 || len(command) != len(list) {
			return cfg, tuskerError(errorConfigInvalid, "verify.command must be a non-empty list of strings, e.g. [claude, -p, --model, sonnet]")
		}
		cfg.Command = command
	}
	if value, ok := lookupConfigValue(resolved.Raw, "verify.timeout"); ok {
		if cfg.Timeout, err = parseVerifyTimeout(fmt.Sprint(value)); err != nil {
			return cfg, err
		}
	}
	if value, ok := lookupConfigValue(resolved.Raw, "verify.jobs"); ok {
		jobs, isInt := value.(int)
		if !isInt || jobs < 1 {
			return cfg, tuskerError(errorConfigInvalid, "verify.jobs must be a positive number")
		}
		cfg.Jobs = jobs
	}
	if value, ok := lookupConfigValue(resolved.Raw, "verify.on_done"); ok {
		cfg.OnDone = strings.TrimSpace(fmt.Sprint(value))
		if cfg.OnDone != "off" && cfg.OnDone != "background" {
			return cfg, tuskerError(errorConfigInvalid, "verify.on_done must be off or background")
		}
	}
	return cfg, nil
}

// parseVerifyTimeout takes a Go duration ("15m") or a number of minutes.
func parseVerifyTimeout(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if minutes, err := strconv.Atoi(raw); err == nil && minutes > 0 {
		return time.Duration(minutes) * time.Minute, nil
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d, nil
	}
	return 0, tuskerError(errorConfigInvalid, "verify timeout must be a duration such as 15m or a number of minutes, got "+raw)
}

// verifyAfterDone starts one detached `tusker verify` for the tasks done just
// closed when verify.on_done is background. It never fails done.
func verifyAfterDone(vault string, ids []string) {
	cfg, err := loadVerifyConfig(vault)
	if err != nil || cfg.OnDone != "background" {
		return
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		return
	}
	var todo []string
	for _, id := range ids {
		if task, ok := idx.Tasks[id]; ok && thinStatus(task) == "done" && stringField(task.Data, "verify_verdict") == "" {
			todo = append(todo, id)
		}
	}
	if len(todo) == 0 {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Printf("verify: not started: %s\n", err)
		return
	}
	logPath := filepath.Join(vault, "verify", "background.log")
	if err := ensureDir(filepath.Dir(logPath)); err != nil {
		fmt.Printf("verify: not started: %s\n", err)
		return
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Printf("verify: not started: %s\n", err)
		return
	}
	defer logFile.Close()
	fmt.Fprintf(logFile, "%s verify %s\n", time.Now().UTC().Format(time.RFC3339), strings.Join(todo, " "))
	cmd := exec.Command(exe, append(append([]string{"verify"}, todo...), "--vault", vault)...)
	cmd.Dir = v7RepoRoot(vault)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		fmt.Printf("verify: not started: %s\n", err)
		return
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	fmt.Printf("verify: %s running in the background (pid %d, log %s)\n", strings.Join(todo, " "), pid, verifyDisplayPath(v7RepoRoot(vault), logPath))
}

func verifyModel(command []string) string {
	for i, arg := range command {
		if (arg == "--model" || arg == "-m") && i+1 < len(command) {
			return command[i+1]
		}
		if value, ok := strings.CutPrefix(arg, "--model="); ok {
			return value
		}
	}
	return filepath.Base(command[0])
}

func verifyDisplayPath(repo, path string) string {
	if rel, err := filepath.Rel(repo, path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return path
}

func verifyOneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func verifyCell(text string) string {
	return strings.ReplaceAll(verifyOneLine(text), "|", `\|`)
}

func verifyTruncate(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return text
}

func firstOr(items []string, fallback string) string {
	if len(items) > 0 {
		return items[0]
	}
	return fallback
}
