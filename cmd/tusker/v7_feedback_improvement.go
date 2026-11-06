package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const feedbackImprovementSchema = "tusker.feedback-improvement/v1"

type feedbackImprovementSource struct {
	Kind    string `json:"kind"`
	Ref     string `json:"ref"`
	Missing bool   `json:"missing,omitempty"`
}
type feedbackImprovementReview struct {
	Decision string `json:"decision"`
	Actor    string `json:"actor,omitempty"`
	Time     string `json:"time,omitempty"`
	Reason   string `json:"reason,omitempty"`
}
type feedbackImprovementApplication struct {
	Reference string `json:"reference"`
	Actor     string `json:"actor"`
	Time      string `json:"time"`
}
type feedbackImprovementMeasurement struct {
	Outcome string `json:"outcome"`
	Report  string `json:"report,omitempty"`
	Rubric  string `json:"rubric,omitempty"`
	Cohort  string `json:"cohort,omitempty"`
}
type feedbackImprovement struct {
	Schema            string                          `json:"schema"`
	ID                string                          `json:"id"`
	ProjectKey        string                          `json:"projectKey"`
	GroupKey          string                          `json:"groupKey"`
	Revision          string                          `json:"revision"`
	Topic             string                          `json:"topic"`
	Problem           string                          `json:"problem"`
	Examples          []string                        `json:"examples"`
	Uncertainties     string                          `json:"uncertainties"`
	ExpectedImpact    string                          `json:"expectedImpact"`
	SmallestChange    string                          `json:"smallestChange"`
	Scope             string                          `json:"scope"`
	QualityGuardrail  string                          `json:"qualityGuardrail"`
	MeasurementPlan   string                          `json:"measurementPlan"`
	SingleIssueReason string                          `json:"singleIssueReason,omitempty"`
	Sources           []feedbackImprovementSource     `json:"sources"`
	Review            feedbackImprovementReview       `json:"review"`
	Application       *feedbackImprovementApplication `json:"application,omitempty"`
	Measurement       feedbackImprovementMeasurement  `json:"measurement"`
	CreatedBy         string                          `json:"createdBy"`
	CreatedAt         string                          `json:"createdAt"`
}

func feedbackImprovementProjectKey(repo string) string {
	abs, _ := filepath.Abs(repo)
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return filepath.Clean(abs)
}
func feedbackImprovementID(project, key string) string {
	return "IMP-" + strings.TrimPrefix(v7Fingerprint([]byte(project+"\n"+key)), "sha256:")[:24]
}
func feedbackImprovementPath(vault, id string) string {
	return filepath.Join(vault, "feedback", "improvements", id+".md")
}

// Check every component owned by the selected vault, including feedback itself.
// Checking only the proposal's immediate parent permits a symlinked feedback
// directory to redirect both reads and writes into another project.
func feedbackImprovementContainedPath(vault, target string) error {
	root, err := filepath.Abs(vault)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("improvement path is outside selected vault: %s", target)
	}
	current := root
	components := []string{}
	if rel != "." {
		components = strings.Split(rel, string(filepath.Separator))
	}
	for i := 0; ; i++ {
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlinked improvement path: %s", current)
		}
		if i < len(components) && !info.IsDir() {
			return fmt.Errorf("improvement ancestor is not a directory: %s", current)
		}
		if i == len(components) {
			return nil
		}
		current = filepath.Join(current, components[i])
	}
}
func readFeedbackImprovement(path string) (feedbackImprovement, error) {
	var p feedbackImprovement
	raw, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	_, body, err := parseFrontmatter(string(raw))
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal([]byte(body), &p); err != nil {
		return p, err
	}
	if p.Schema != feedbackImprovementSchema {
		return p, fmt.Errorf("unsupported improvement schema")
	}
	p.Revision = v7Fingerprint(raw)
	return p, nil
}
func listFeedbackImprovements(vault, repo string) ([]feedbackImprovement, error) {
	out := []feedbackImprovement{}
	if err := feedbackImprovementContainedPath(vault, filepath.Join(vault, "feedback", "improvements")); err != nil {
		return nil, err
	}
	paths, err := filepath.Glob(filepath.Join(vault, "feedback", "improvements", "*.md"))
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		if err := feedbackImprovementContainedPath(vault, path); err != nil {
			return nil, err
		}
		p, err := readFeedbackImprovement(path)
		if err != nil {
			return nil, err
		}
		if p.ProjectKey != feedbackImprovementProjectKey(repo) {
			continue
		}
		for i := range p.Sources {
			if p.Sources[i].Kind == "note" {
				ref := filepath.Clean(p.Sources[i].Ref)
				p.Sources[i].Missing = filepath.IsAbs(ref) || ref == ".." || strings.HasPrefix(ref, ".."+string(filepath.Separator)) || !fileExists(filepath.Join(vault, ref))
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
func validateFeedbackImprovement(p feedbackImprovement) error {
	for key, value := range map[string]string{"groupKey": p.GroupKey, "topic": p.Topic, "problem": p.Problem, "uncertainties": p.Uncertainties, "expectedImpact": p.ExpectedImpact, "smallestChange": p.SmallestChange, "scope": p.Scope, "qualityGuardrail": p.QualityGuardrail, "measurementPlan": p.MeasurementPlan} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("improvement requires %s", key)
		}
	}
	if len(p.Examples) == 0 || len(p.Sources) == 0 {
		return fmt.Errorf("improvement requires examples and cited sources")
	}
	for _, example := range p.Examples {
		if strings.TrimSpace(example) == "" {
			return fmt.Errorf("improvement examples cannot be blank")
		}
	}
	notes := map[string]bool{}
	for _, source := range p.Sources {
		if strings.TrimSpace(source.Ref) == "" || (source.Kind != "note" && source.Kind != "signal" && source.Kind != "evaluation") {
			return fmt.Errorf("source requires note, signal or evaluation kind and reference")
		}
		if source.Kind == "note" {
			ref := filepath.ToSlash(filepath.Clean(source.Ref))
			if filepath.IsAbs(source.Ref) || !strings.HasPrefix(ref, "feedback/agents/") {
				return fmt.Errorf("note source must be vault-relative under feedback/agents")
			}
			notes[ref] = true
		}
	}
	if len(notes) < feedbackCandidateDefaultThreshold && strings.TrimSpace(p.SingleIssueReason) == "" {
		return fmt.Errorf("below recurrence threshold: explain singleIssueReason")
	}
	switch p.Review.Decision {
	case "pending", "accepted", "rejected", "deferred":
	default:
		return fmt.Errorf("invalid review decision")
	}
	if p.Review.Decision != "pending" && (strings.TrimSpace(p.Review.Actor) == "" || strings.TrimSpace(p.Review.Time) == "" || strings.TrimSpace(p.Review.Reason) == "") {
		return fmt.Errorf("review decision requires actor, time and reason")
	}
	if p.Application != nil && (strings.TrimSpace(p.Application.Reference) == "" || strings.TrimSpace(p.Application.Actor) == "" || strings.TrimSpace(p.Application.Time) == "") {
		return fmt.Errorf("application requires reference, actor and time")
	}
	switch p.Measurement.Outcome {
	case "not_measured":
	case "improved", "regressed", "inconclusive":
		if strings.TrimSpace(p.Measurement.Report) == "" || strings.TrimSpace(p.Measurement.Rubric) == "" || strings.TrimSpace(p.Measurement.Cohort) == "" {
			return fmt.Errorf("measured effect requires report, rubric and cohort references")
		}
	default:
		return fmt.Errorf("invalid measurement outcome")
	}
	return nil
}
func writeFeedbackImprovement(vault, repo, id string, p feedbackImprovement, actor string) (feedbackImprovement, error) {
	if err := feedbackImprovementContainedPath(vault, filepath.Join(vault, "feedback", "improvements")); err != nil {
		return p, err
	}
	project := feedbackImprovementProjectKey(repo)
	if p.ProjectKey != "" && p.ProjectKey != project {
		return p, fmt.Errorf("improvement belongs to another project")
	}
	if strings.TrimSpace(actor) == "" {
		return p, fmt.Errorf("improvement requires author")
	}
	// Serialize this feedback collection across CLI and Serve without requiring
	// a project SKILL.md: feedback-only vaults are supported existing targets.
	vaultIdentity := feedbackImprovementProjectKey(vault)
	lock, err := acquireV7LockForIdentity("feedback-improvements:"+vaultIdentity, vault, v7DocumentLockTimeout)
	if err != nil {
		return p, err
	}
	defer lock.Close()
	p.GroupKey = normalizedFeedbackDedupeKey(p.GroupKey)
	expectedID := feedbackImprovementID(project, p.GroupKey)
	if (id != "" && id != expectedID) || (p.ID != "" && p.ID != expectedID) {
		return p, fmt.Errorf("improvement identity or project does not match")
	}
	path := feedbackImprovementPath(vault, expectedID)
	if err := feedbackImprovementContainedPath(vault, path); err != nil {
		return p, err
	}
	expected := map[string][]byte{}
	var old feedbackImprovement
	if id == "" {
		if fileExists(path) {
			return p, fmt.Errorf("improvement already exists: %s", expectedID)
		}
		p.CreatedBy = actor
		p.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	} else {
		old, err = readFeedbackImprovement(path)
		if err != nil {
			return p, err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return p, err
		}
		if p.Revision == "" || p.Revision != old.Revision || v7Fingerprint(raw) != old.Revision {
			return p, fmt.Errorf("stale improvement revision; reload before updating")
		}
		if old.ProjectKey != project {
			return p, fmt.Errorf("improvement belongs to another project")
		}
		expected[path] = raw
		p.CreatedBy = old.CreatedBy
		p.CreatedAt = old.CreatedAt
	}
	p.Schema = feedbackImprovementSchema
	p.ID = expectedID
	p.ProjectKey = project
	if p.Review.Decision == "" {
		p.Review.Decision = "pending"
	}
	if p.Measurement.Outcome == "" {
		p.Measurement.Outcome = "not_measured"
	}
	if p.Review.Decision != old.Review.Decision || p.Review.Reason != old.Review.Reason {
		if p.Review.Decision != "pending" {
			p.Review.Actor = actor
			p.Review.Time = time.Now().UTC().Format(time.RFC3339Nano)
		}
	} else {
		p.Review.Actor = old.Review.Actor
		p.Review.Time = old.Review.Time
	}
	if p.Application != nil {
		if old.Application == nil || old.Application.Reference != p.Application.Reference {
			p.Application.Actor = actor
			p.Application.Time = time.Now().UTC().Format(time.RFC3339Nano)
		} else {
			p.Application.Actor = old.Application.Actor
			p.Application.Time = old.Application.Time
		}
	}
	for i := range p.Sources {
		p.Sources[i].Missing = false
		if p.Sources[i].Kind == "note" {
			p.Sources[i].Ref = filepath.ToSlash(filepath.Clean(p.Sources[i].Ref))
		}
	}
	if err := validateFeedbackImprovement(p); err != nil {
		return p, err
	}
	p.Revision = ""
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return p, err
	}
	content := "---\nschema: " + feedbackImprovementSchema + "\nkind: feedback_improvement\n---\n" + string(raw) + "\n"
	if err := feedbackImprovementContainedPath(vault, path); err != nil {
		return p, err
	}
	if err := ensureDir(filepath.Dir(path)); err != nil {
		return p, err
	}
	if err := feedbackImprovementContainedPath(vault, path); err != nil {
		return p, err
	}
	if err := commitV7DocumentWritesExpecting(map[string]string{path: content}, expected); err != nil {
		return p, err
	}
	return readFeedbackImprovement(path)
}
func feedbackImprovementCmd(args Args, action string) error {
	vault, repo, err := feedbackSingleTarget(args)
	if err != nil {
		return err
	}
	if action == "list" {
		items, err := listFeedbackImprovements(vault, repo)
		if err != nil {
			return err
		}
		emitJSON(items)
		return nil
	}
	if action != "add" && action != "update" {
		return fmt.Errorf("expected improvement add, update or list")
	}
	raw, err := os.ReadFile(args.String("file"))
	if err != nil {
		return err
	}
	var p feedbackImprovement
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return err
	}
	id := ""
	if action == "update" {
		id = firstNonEmpty(args.String("_pos0"), args.String("id"))
		if id == "" {
			return fmt.Errorf("improvement update requires id")
		}
	}
	result, err := writeFeedbackImprovement(vault, repo, id, p, firstNonEmpty(args.String("actor"), defaultActorName()))
	if err != nil {
		return err
	}
	emitJSON(result)
	return nil
}

// Improvement notes have their own feedback schema; they are not executable
// work or task/knowledge proposals. Validate them in the normal vault pass.
func validateFeedbackImprovementNote(note Note, ctx validationContext, where string) []Issue {
	issues := []Issue{}
	invalid := func(message string) {
		issues = append(issues, issue("FEEDBACK_IMPROVEMENT_INVALID", message, where, "use feedback improvement add/update with a complete cited proposal", nil))
	}
	if stringField(note.Data, "schema") != feedbackImprovementSchema {
		invalid("improvement frontmatter schema must be " + feedbackImprovementSchema)
	}
	if stringField(note.Data, "kind") != "feedback_improvement" {
		invalid("improvement frontmatter kind must be feedback_improvement")
	}
	var p feedbackImprovement
	decoder := json.NewDecoder(strings.NewReader(note.Body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		invalid("invalid improvement JSON: " + err.Error())
		return issues
	}
	if p.Schema != feedbackImprovementSchema {
		invalid("improvement body schema must be " + feedbackImprovementSchema)
	}
	if err := validateFeedbackImprovement(p); err != nil {
		invalid(err.Error())
	}
	expectedID := feedbackImprovementID(feedbackImprovementProjectKey(v7RepoRoot(ctx.VaultPath)), normalizedFeedbackDedupeKey(p.GroupKey))
	expectedPath := "feedback/improvements/" + expectedID + ".md"
	if p.ID != expectedID {
		invalid("improvement ID does not match selected project and group")
	}
	if p.ProjectKey != feedbackImprovementProjectKey(v7RepoRoot(ctx.VaultPath)) {
		invalid("improvement projectKey does not match selected vault")
	}
	if filepath.ToSlash(note.RelativePath) != expectedPath {
		invalid("improvement must be stored at " + expectedPath)
	}
	if err := feedbackImprovementContainedPath(ctx.VaultPath, filepath.Join(ctx.VaultPath, filepath.FromSlash(note.RelativePath))); err != nil {
		invalid(err.Error())
	}
	if strings.TrimSpace(p.CreatedBy) == "" {
		invalid("improvement requires createdBy")
	}
	if _, err := time.Parse(time.RFC3339Nano, p.CreatedAt); err != nil {
		invalid("improvement requires a valid createdAt timestamp")
	}
	return issues
}
