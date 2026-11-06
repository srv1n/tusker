package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func measureCmd(args Args) error {
	ids := []string{}
	seen := map[string]bool{}
	for _, raw := range strings.Split(args.String("tasks"), ",") {
		id := strings.ToUpper(strings.TrimSpace(raw))
		if id != "" && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	if len(ids) == 0 || len(ids) > 100 {
		return tuskerError(errorInvalidArg, "measure requires an explicit nonempty --tasks set of at most 100 task IDs")
	}
	vault, project, err := workMeasurementProject(args)
	if err != nil {
		return err
	}
	idx, err := loadV7Index(vault)
	if err != nil {
		return err
	}
	states := map[string]string{}
	for _, id := range ids {
		task, ok := idx.Tasks[id]
		if !ok {
			return tuskerError(errorInvalidArg, "task is not in selected vault/project: "+id)
		}
		states[id] = stringField(task.Data, "status")
	}
	prices, err := readWorkMeasurementPrices(args.String("prices"))
	if err != nil {
		return err
	}
	report, err := CollectWorkMeasurement(WorkMeasurementCollectOptions{StateRoot: DefaultStateRoot(), ProjectID: project, TaskIDs: ids, TaskStates: states})
	if err != nil {
		return err
	}
	// Tracker timestamps are calendar bounds only, never active-work observations.
	for i := range report.Tasks {
		note := idx.Tasks[report.Tasks[i].TaskID]
		enrichWorkMeasurementTask(&report.Tasks[i], note)
		report.Tasks[i].Sources = append(report.Tasks[i].Sources, WorkMeasurementSource{ProjectID: project, TaskID: report.Tasks[i].TaskID, File: note.AbsolutePath, Availability: "observed", Reason: "tracker state and calendar bounds"})
		report.Tasks[i].CreatedAt = stringField(note.Data, "created_at")
		if report.Tasks[i].State == "done" || report.Tasks[i].State == "closed" {
			report.Tasks[i].ClosedAt = stringField(note.Data, "closed_at")
		}
	}
	if manifest := args.String("transcripts"); manifest != "" {
		if err := ApplyWorkMeasurementTranscripts(&report, manifest); err != nil {
			return err
		}
	}
	metrics := BuildWorkMeasurementMetrics(report, prices)
	report.Metrics = &metrics
	if args.Bool("signals") {
		signals := DeriveWorkMeasurementSignals(report)
		report.Signals = &signals
	}
	if args.Bool("json") {
		emitJSON(report)
		return nil
	}
	fmt.Print(renderWorkMeasurementMarkdown(report))
	return nil
}
func renderWorkMeasurementMarkdown(report WorkMeasurement) string {
	m := report.Metrics
	if m == nil {
		v := BuildWorkMeasurementMetrics(report, nil)
		m = &v
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Coverage complete: %t.\n\n", report.Complete)
	fmt.Fprintf(&b, "# Work measurement\n\nProject: %s; cohort: %s.\n\n%d tasks; %d closed; %d unresolved; %d attempts (%d with usage).\n\n| Metric | Value | Coverage / limitation |\n| --- | ---: | --- |\n", report.ProjectID, strings.Join(report.TaskIDs, ", "), m.CohortTasks, m.ClosedTasks, m.UnresolvedTasks, m.Attempts, m.AttemptsWithUsage)
	rows := []struct {
		name  string
		value WorkMeasurementValue
	}{{"Command-checked tasks", m.CommandCheckedTasks}, {"Later-rework tasks", m.LaterReworkTasks}, {"Measured tokens", m.Tokens}, {"Accepted outcomes (independent review)", m.AcceptedOutcomes}, {"API-equivalent USD", m.APIEquivalentUSD}, {"Actual charges USD", m.ActualChargesUSD}, {"Subscription usage", m.SubscriptionUsage}, {"Cost numerator USD", m.CostNumerator}, {"Cost denominator", m.CostDenominator}, {"Cost per accepted outcome USD", m.CostPerAcceptedOutcome}, {"Task calendar seconds (union)", m.CalendarSeconds}, {"Observed active seconds", m.ActiveSeconds}, {"Observed waiting seconds", m.WaitingSeconds}, {"Human turns (count, not minutes)", m.HumanTurns}, {"Human rescue turns", m.HumanRescue}, {"Tusker commands", m.TuskerCommands}, {"Command failures", m.CommandFailures}, {"Command retries", m.CommandRetries}, {"Command duration seconds", m.CommandDurationSeconds}, {"Command output bytes", m.CommandOutputBytes}}
	for _, r := range rows {
		value := "unknown"
		if r.value.Value != nil {
			value = fmt.Sprintf("%g", *r.value.Value)
		}
		fmt.Fprintf(&b, "| %s | %s | %s: %s |\n", r.name, value, r.value.Availability, wmMarkdownCell(wmSafeText(r.value.Reason)))
	}
	fmt.Fprintf(&b, "\nClosed state alone is not independent acceptance.\n\n%s\n\n## Usage by model and effort\n", m.UnknownGaps)
	for _, g := range m.Usage {
		fmt.Fprintf(&b, "\n- Model %s; effort %s: input %s; cached input %s; output %s; total %s.\n", wmSafeText(g.Model), wmSafeText(g.Effort), wmDisplayValue(g.InputTokens), wmDisplayValue(g.CachedInputTokens), wmDisplayValue(g.OutputTokens), wmDisplayValue(g.TotalTokens))
		for _, source := range g.TotalTokens.Sources {
			fmt.Fprintf(&b, "  - %s\n", wmMarkdownSource(source))
		}
	}
	b.WriteString("\n## Task outcomes and sources\n")
	for _, t := range report.Tasks {
		fmt.Fprintf(&b, "\n- %s: %s; %d attempts.\n", t.TaskID, t.State, len(t.Attempts))
		for _, d := range t.Diagnostics {
			fmt.Fprintf(&b, "  - Coverage: %s\n", wmSafeText(d))
		}
		for _, s := range t.Sources {
			fmt.Fprintf(&b, "  - %s\n", wmMarkdownSource(s))
		}
		for _, a := range t.Attempts {
			fmt.Fprintf(&b, "  - Attempt %s: %s; model %s; effort %s; attribution %s.\n", a.AttemptID, a.Outcome, a.Model, a.Effort, a.Attribution.State)
			for _, d := range a.Diagnostics {
				fmt.Fprintf(&b, "    - Coverage: %s\n", wmSafeText(d))
			}
			for _, s := range a.Sources {
				fmt.Fprintf(&b, "    - %s\n", wmMarkdownSource(s))
			}
		}
	}
	for _, t := range report.Transcripts {
		fmt.Fprintf(&b, "\n- Transcript %s: %s; tasks %s.\n", t.SessionID, t.Attribution.State, strings.Join(t.TaskIDs, ", "))
		for _, d := range t.Diagnostics {
			fmt.Fprintf(&b, "  - Coverage: %s\n", wmSafeText(d))
		}
		for _, s := range t.Sources {
			fmt.Fprintf(&b, "  - %s\n", wmMarkdownSource(s))
		}
	}
	for _, d := range append(report.Diagnostics, m.Diagnostics...) {
		fmt.Fprintf(&b, "\n- Coverage: %s\n", wmSafeText(d))
	}
	if report.Signals != nil {
		b.WriteString("\n## Investigation signals\n")
		for _, e := range report.Signals.Explanations {
			fmt.Fprintf(&b, "\n- %s: %s — %s\n", e.Rule, e.State, wmSafeText(e.Reason))
			for _, s := range e.Sources {
				fmt.Fprintf(&b, "  - %s\n", wmMarkdownSource(s))
			}
		}
	}
	return b.String()
}
func wmMarkdownCell(s string) string { return strings.NewReplacer("|", "\\|", "\n", " ").Replace(s) }

func workMeasurementProject(args Args) (string, string, error) {
	selector := strings.TrimSpace(args.String("project"))
	if selector != "" {
		if args.String("vault") != "" {
			return "", "", tuskerError(errorInvalidArg, "use either --project or --vault")
		}
		store, cleanupSnapshot, err := openWorkMeasurementSnapshot(DefaultStateRoot())
		if err != nil {
			return "", "", err
		}
		defer cleanupSnapshot()
		server := newServeServer("", "", "", store, nil)
		project, err := server.projectForSnapshot(selector)
		if err != nil {
			return "", "", err
		}
		return project.VaultRoot, project.ProjectID, nil
	}
	explicitVault := strings.TrimSpace(args.String("vault"))
	vault := ""
	repo := ""
	if explicitVault != "" {
		var err error
		vault, err = filepath.Abs(explicitVault)
		if err != nil {
			return "", "", err
		}
	} else {
		var err error
		vault, err = discoverVault(mustGetwd())
		if err != nil {
			return "", "", err
		}
		repo, _ = gitFactOutput(mustGetwd(), "rev-parse", "--show-toplevel")
	}
	store, cleanupSnapshot, snapshotErr := openWorkMeasurementSnapshot(DefaultStateRoot())
	if snapshotErr == nil {
		defer cleanupSnapshot()
		projects, err := loadRegisteredProjects(store, registeredProjectLoadOptions{MetadataOnly: true, LoadDisabled: true})
		if err != nil {
			return "", "", err
		}
		matches := []RegisteredProject{}
		for _, loaded := range projects {
			candidate := loaded.Project
			vaultMatch := vault != "" && sameCanonicalProjectPath(candidate.VaultRoot, vault)
			repoMatch := explicitVault == "" && strings.TrimSpace(repo) != "" && sameCanonicalProjectPath(candidate.RepoRoot, repo)
			if vaultMatch || repoMatch {
				matches = append(matches, candidate)
			}
		}
		if len(matches) > 1 {
			return "", "", tuskerError(errorInvalidArg, "multiple registered projects match current repository/vault; select --project explicitly")
		}
		if len(matches) == 1 {
			project := matches[0]
			if vault != "" && !sameCanonicalProjectPath(vault, project.VaultRoot) {
				return "", "", registeredProjectVaultError(mustGetwd(), project)
			}
			return project.VaultRoot, project.ProjectID, nil
		}
	} else if !os.IsNotExist(snapshotErr) {
		return "", "", snapshotErr
	}
	if vault == "" {
		return "", "", tuskerError(errorNotFound, "no local vault or registered project found; select --vault or --project")
	}
	project, err := resolveV7ProjectID(vault)
	return vault, project, err
}

// Enrich from durable task evidence only. Lifecycle closure alone is not review.
func enrichWorkMeasurementTask(task *WorkMeasurementTask, note Note) {
	acceptedBy := stringField(note.Data, "accepted_by")
	if (task.State == "done" || task.State == "closed") && (strings.HasPrefix(acceptedBy, "human:") || strings.HasPrefix(acceptedBy, "reviewer:")) {
		if _, ok := parseTuskerTime(stringField(note.Data, "accepted_at")); ok {
			accepted := true
			task.ReviewAccepted = &accepted
		}
	}
	for _, row := range parseV7VerificationRows(note.Body) {
		if strings.HasPrefix(strings.TrimSpace(row.Check), "command:") && (row.Result == "pass" || row.Result == "fail") {
			checked := true
			task.CommandChecks = &checked
			break
		}
	}
	if stringField(note.Data, "status") == "rework" {
		rework := true
		task.LaterRework = &rework
	}
	if task.ReviewAccepted != nil || task.CommandChecks != nil || task.LaterRework != nil {
		task.Sources = append(task.Sources, WorkMeasurementSource{TaskID: task.TaskID, File: note.AbsolutePath, Availability: "observed", Reason: "durable task acceptance, verification or current rework evidence"})
	}
}

func wmDisplayValue(v WorkMeasurementValue) string {
	if v.Value == nil {
		return "unknown"
	}
	return fmt.Sprintf("%g (%s)", *v.Value, v.Availability)
}

var wmAbsolutePath = regexp.MustCompile(`/[^\s|]+`)

func wmSafeText(s string) string {
	return wmAbsolutePath.ReplaceAllStringFunc(s, func(path string) string {
		sum := sha256.Sum256([]byte(path))
		return filepath.Base(path) + fmt.Sprintf(" [ref %x]", sum[:6])
	})
}
func wmMarkdownSource(s WorkMeasurementSource) string {
	sum := sha256.Sum256([]byte(s.File + "\x00" + s.EventID + "\x00" + s.ContentID))
	return fmt.Sprintf("%s:%d [ref %x]", filepath.Base(s.File), s.StartLine, sum[:6])
}
