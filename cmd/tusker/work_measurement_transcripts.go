package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const workTranscriptFileLimit int64 = 64 << 20
const workTranscriptInvocationLimit int64 = 256 << 20

// WorkMeasurementTranscript keeps session observations unallocated. Even an
// observed command does not prove ownership of the conversation's usage.
type WorkMeasurementTranscript struct {
	Commands        []WorkMeasurementCommandObservation `json:"commands"`
	SessionID       string                              `json:"session_id,omitempty"`
	ParentSessionID string                              `json:"parent_session_id,omitempty"`
	Provider        string                              `json:"provider"`
	ProjectID       string                              `json:"project_id"`
	Repository      string                              `json:"repository"`
	TaskIDs         []string                            `json:"task_ids"`
	Attribution     WorkMeasurementAttribution          `json:"attribution"`
	Usage           []WorkMeasurementUsage              `json:"usage"`
	HumanTurns      WorkMeasurementValue                `json:"human_turns"`
	Sources         []WorkMeasurementSource             `json:"sources"`
	Diagnostics     []string                            `json:"diagnostics"`
	Complete        bool                                `json:"complete"`
}

type WorkMeasurementTranscriptManifest struct {
	Schema string                           `json:"schema"`
	Files  []WorkMeasurementTranscriptInput `json:"files"`
}
type WorkMeasurementTranscriptInput struct {
	Path       string `json:"path"`
	Provider   string `json:"provider"`
	ProjectID  string `json:"project_id"`
	Repository string `json:"repository"`
	SessionID  string `json:"session_id,omitempty"`
}

// ApplyWorkMeasurementTranscripts reads only literal manifest selections. Paths
// are relative to the manifest. Parent directory aliases are canonicalized once;
// leaf symlinks and changes to that selected identity are refused.
func ApplyWorkMeasurementTranscripts(report *WorkMeasurement, manifestPath string) error {
	if report == nil {
		return fmt.Errorf("measurement report is nil")
	}
	data, err := readWorkTranscriptFile(manifestPath, 1<<20)
	if err != nil {
		return fmt.Errorf("transcript manifest: %w", err)
	}
	var manifest WorkMeasurementTranscriptManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return fmt.Errorf("transcript manifest: %w", err)
	}
	if manifest.Schema != "tusker.transcript-manifest/v1" {
		return fmt.Errorf("unsupported transcript manifest schema %q", manifest.Schema)
	}
	seenPaths, seenSessions := map[string]bool{}, map[string]int{}
	for i, t := range report.Transcripts {
		if t.SessionID != "" {
			seenSessions[t.Provider+":"+t.SessionID] = i
		}
	}
	var consumed int64
	for _, in := range manifest.Files {
		path := in.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(manifestPath), path)
		}
		path, err = filepath.Abs(filepath.Clean(path))
		if err != nil {
			return err
		}
		// Canonicalize the explicitly selected parent, not the file itself: a
		// leaf symlink must never enlarge the allowlist.
		if canonical, canonicalErr := canonicalWorkTranscriptPath(path); canonicalErr == nil {
			path = canonical
		}
		if seenPaths[path] {
			report.Diagnostics = append(report.Diagnostics, "duplicate transcript selection: "+path)
			continue
		}
		seenPaths[path] = true
		t := WorkMeasurementTranscript{SessionID: in.SessionID, Provider: in.Provider, ProjectID: in.ProjectID, Repository: in.Repository, Complete: true, Attribution: WorkMeasurementAttribution{State: "unlinked", Basis: "explicit_selection", Confidence: "unknown"}}
		source := WorkMeasurementSource{ProjectID: in.ProjectID, File: path, Availability: "observed"}
		t.Sources = []WorkMeasurementSource{source}
		fail := func(reason string) {
			t.Complete = false
			t.Diagnostics = append(t.Diagnostics, reason)
			report.Complete = false
		}
		if in.ProjectID != report.ProjectID || in.Repository == "" {
			fail("project/repository context mismatch or missing")
			report.Transcripts = append(report.Transcripts, t)
			continue
		}
		if in.Provider != "codex" && in.Provider != "claude" {
			fail("unsupported provider")
			report.Transcripts = append(report.Transcripts, t)
			continue
		}
		remaining := workTranscriptInvocationLimit - consumed
		limit := workTranscriptFileLimit
		if remaining < limit {
			limit = remaining
		}
		if limit <= 0 {
			fail("invocation byte limit reached")
			report.Transcripts = append(report.Transcripts, t)
			continue
		}
		content, readErr := readWorkTranscriptFile(path, limit)
		consumed += int64(len(content))
		if readErr != nil && strings.Contains(readErr.Error(), "byte limit") {
			consumed += limit - int64(len(content))
		}
		if readErr != nil {
			fail(readErr.Error())
		}
		var competingTaskIDs []string
		if len(content) > 0 {
			digest := sha256.Sum256(content)
			t.Sources[0].ContentID = "sha256:" + hex.EncodeToString(digest[:])
			competingTaskIDs = parseWorkTranscript(&t, content, report.TaskIDs)
		}
		if !t.Complete {
			report.Complete = false
		}
		key := t.Provider + ":" + t.SessionID
		if priorIndex, exists := seenSessions[key]; t.SessionID != "" && exists {
			prior := &report.Transcripts[priorIndex]
			identical := len(prior.Sources) > 0 && prior.Sources[0].ContentID != "" && prior.Sources[0].ContentID == t.Sources[0].ContentID && prior.ProjectID == t.ProjectID && prior.Repository == t.Repository
			if !identical || !prior.Complete || !t.Complete {
				prior.Complete = false
				prior.HumanTurns = wmUnknown("conflicting or incomplete duplicate session observations")
				prior.Diagnostics = append(prior.Diagnostics, "conflicting or incomplete duplicate transcript session")
				report.Complete = false
			}
			report.Diagnostics = append(report.Diagnostics, "duplicate transcript session: "+key)
			continue
		}
		if t.SessionID != "" {
			seenSessions[key] = len(report.Transcripts)
		}
		managed := []string{}
		for _, task := range report.Tasks {
			for _, attempt := range task.Attempts {
				if attempt.Provider == t.Provider && t.SessionID != "" && attempt.SessionID == t.SessionID {
					managed = appendUniqueTranscript(managed, task.TaskID)
				}
			}
		}
		identityValid := true
		for _, diagnostic := range t.Diagnostics {
			if strings.Contains(diagnostic, "mismatch") || strings.Contains(diagnostic, "unsupported") || strings.Contains(diagnostic, "symlink") || strings.Contains(diagnostic, "nonregular") {
				identityValid = false
			}
		}
		if len(managed) > 0 && identityValid {
			combined := appendUniqueTranscript(append([]string{}, managed...), competingTaskIDs...)
			if len(combined) <= 1 {
				t.TaskIDs = managed
				t.Attribution = WorkMeasurementAttribution{State: "linked", Basis: "managed_session_identity", Confidence: "explicit"}
			} else {
				t.TaskIDs = appendUniqueTranscript(append([]string{}, managed...), t.TaskIDs...)
				t.Attribution.State = "ambiguous"
				t.Diagnostics = append(t.Diagnostics, "managed identity coexists with other task candidates")
			}
			t.Usage = nil
			t.Diagnostics = append(t.Diagnostics, "usage retained in managed records; transcript usage suppressed")
		}
		report.Commands = append(report.Commands, t.Commands...)
		report.Transcripts = append(report.Transcripts, t)
	}
	return nil
}

func readWorkTranscriptFile(path string, limit int64) ([]byte, error) {
	return readWorkTranscriptFileAfterRead(path, limit, nil)
}
func canonicalWorkTranscriptPath(path string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(abs)), nil
}
func readWorkTranscriptFileAfterRead(path string, limit int64, afterRead func()) ([]byte, error) {
	abs, err := canonicalWorkTranscriptPath(path)
	if err != nil {
		return nil, err
	}
	parentBefore, err := os.Stat(filepath.Dir(abs))
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("symlink selection refused")
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("nonregular transcript refused")
	}
	f, err := os.Open(abs)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, fmt.Errorf("transcript changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return data, err
	}
	if afterRead != nil {
		afterRead()
	}
	after, statErr := f.Stat()
	pathAfter, pathErr := os.Lstat(abs)
	parentAfter, parentErr := os.Stat(filepath.Dir(abs))
	canonicalAfter, canonicalErr := canonicalWorkTranscriptPath(path)
	if parentErr != nil || canonicalErr != nil || canonicalAfter != abs || !os.SameFile(parentBefore, parentAfter) {
		return data, fmt.Errorf("transcript selected parent changed while reading")
	}
	if statErr != nil || pathErr != nil || !os.SameFile(opened, after) || !os.SameFile(opened, pathAfter) || opened.Size() != after.Size() || !opened.ModTime().Equal(after.ModTime()) || opened.Size() != pathAfter.Size() || !opened.ModTime().Equal(pathAfter.ModTime()) {
		return data, fmt.Errorf("transcript changed while reading")
	}
	if int64(len(data)) > limit {
		data = data[:limit]
		if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
			data = data[:i+1]
		} else {
			data = nil
		}
		return data, fmt.Errorf("transcript byte limit reached; trailing record omitted")
	}
	return data, nil
}

var transcriptTaskPattern = regexp.MustCompile(`\b[A-Z][A-Z0-9]*-T-[0-9]+\b`)
var transcriptCommandPattern = regexp.MustCompile(`^(?:rtk(?: proxy)? )?tusker (?:start|done|show) ([A-Z][A-Z0-9]*-T-[0-9]+)(?: |$)`)

func parseWorkTranscript(t *WorkMeasurementTranscript, data []byte, selected []string) []string {
	allowed := map[string]bool{}
	for _, id := range selected {
		allowed[id] = true
	}
	candidates, observed := []string{}, []string{}
	competingTaskIDs := []string{}
	pending := map[string]string{}
	commands := map[string]WorkMeasurementCommandObservation{}
	seen := map[string]bool{}
	human := float64(0)
	records := 0
	supported := 0
	model, effort := "", ""
	seenUsage := map[string]bool{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), int(workTranscriptFileLimit))
	for line := 1; scanner.Scan(); line++ {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Complete = false
			t.Diagnostics = append(t.Diagnostics, fmt.Sprintf("malformed record at line %d", line))
			continue
		}
		records++
		typ := wtString(r, "type")
		if (t.Provider == "codex" && (typ == "session_meta" || typ == "event_msg" || typ == "response_item" || typ == "turn_context")) || (t.Provider == "claude" && (typ == "user" || typ == "assistant" || typ == "system" || typ == "progress" || typ == "summary" || typ == "file-history-snapshot")) {
			supported++
		} else {
			t.Complete = false
			t.Diagnostics = append(t.Diagnostics, fmt.Sprintf("unsupported record shape at line %d", line))
			continue
		}
		// Claude's version is a CLI release, not a transcript schema version.
		version := wtString(r, "schema_version")
		if t.Provider == "codex" && version == "" {
			version = wtString(r, "version")
		}
		if version != "" && version != "1" {
			supported--
			t.Complete = false
			t.Diagnostics = append(t.Diagnostics, "unsupported record version")
			continue
		}
		payload := wtMap(r, "payload")
		message := wtMap(r, "message")
		if t.Provider == "codex" && (typ == "event_msg" || typ == "response_item") {
			inner := wtString(payload, "type")
			known := false
			for _, name := range []string{"user_message", "agent_message", "agent_reasoning", "token_count", "task_started", "task_complete", "turn_aborted", "context_compacted", "message", "function_call", "function_call_output", "reasoning", "custom_tool_call", "custom_tool_call_output", "web_search_call", "image_generation_call", "local_shell_call"} {
				if inner == name {
					known = true
					break
				}
			}
			if !known {
				supported--
				t.Complete = false
				t.Diagnostics = append(t.Diagnostics, fmt.Sprintf("unsupported inner record shape at line %d", line))
				continue
			}
		}
		source := t.Sources[0]
		source.StartLine = line
		source.EndLine = line
		digest := sha256.Sum256(raw)
		source.ContentID = "sha256:" + hex.EncodeToString(digest[:])
		source.EventID = wtString(r, "uuid", "id")
		if source.EventID == "" {
			source.EventID = source.ContentID
		}
		if seen[source.EventID] {
			continue
		}
		seen[source.EventID] = true
		if typ == "turn_context" {
			model = wtString(payload, "model")
			effort = wtString(payload, "effort", "reasoning_effort")
		}
		if typ == "session_meta" {
			sid := wtString(payload, "id", "session_id")
			if t.SessionID != "" && sid != "" && t.SessionID != sid {
				t.Complete = false
				t.Usage = nil
				t.Commands = nil
				t.TaskIDs = nil
				t.Diagnostics = append(t.Diagnostics, "session identity mismatch")
				return nil
			}
			if sid != "" {
				t.SessionID = sid
			}
			if cwd := wtString(payload, "cwd"); cwd != "" && filepath.Clean(cwd) != filepath.Clean(t.Repository) {
				t.Complete = false
				t.Usage = nil
				t.Commands = nil
				t.TaskIDs = nil
				t.Diagnostics = append(t.Diagnostics, "record repository mismatch")
				return nil
			}
			t.ParentSessionID = wtString(payload, "parent_thread_id", "parent_session_id")
		}
		if sid := wtString(r, "sessionId", "session_id"); sid != "" {
			if t.SessionID != "" && t.SessionID != sid {
				t.Complete = false
				t.Usage = nil
				t.Commands = nil
				t.TaskIDs = nil
				t.Diagnostics = append(t.Diagnostics, "session identity mismatch")
				return nil
			}
			t.SessionID = sid
		}
		if cwd := wtString(r, "cwd"); cwd != "" && filepath.Clean(cwd) != filepath.Clean(t.Repository) {
			t.Complete = false
			t.Usage = nil
			t.Commands = nil
			t.TaskIDs = nil
			t.Diagnostics = append(t.Diagnostics, "record repository mismatch")
			return nil
		}
		if parent := wtString(r, "parentSessionId", "parent_session_id"); parent != "" {
			t.ParentSessionID = parent
		}
		// Keep out-of-cohort candidates for ambiguity checks; selection cannot
		// make a session spanning multiple tasks exclusively owned by one task.
		// Text alone remains a candidate, including commands quoted in tool output.
		for _, id := range transcriptTaskPattern.FindAllString(string(raw), -1) {
			competingTaskIDs = appendUniqueTranscript(competingTaskIDs, id)
			if allowed[id] {
				candidates = appendUniqueTranscript(candidates, id)
			}
		}
		if t.Provider == "codex" {
			if typ == "event_msg" && wtString(payload, "type") == "user_message" {
				human++
			}
			if typ == "response_item" && wtString(payload, "type") == "function_call" {
				name := wtString(payload, "name")
				if name == "exec_command" || name == "shell_command" {
					var args map[string]any
					_ = json.Unmarshal([]byte(wtString(payload, "arguments")), &args)
					cmd := wtString(args, "cmd", "command")
					cwd := wtString(args, "workdir", "cwd")
					if cwd == "" {
						cwd = t.Repository
					}
					if filepath.Clean(cwd) == filepath.Clean(t.Repository) {
						commands[wtString(payload, "call_id")] = wtCommand(cmd, wtString(payload, "call_id"), *t, source, allowed)
						if match := transcriptCommandPattern.FindStringSubmatch(cmd); len(match) > 1 && allowed[match[1]] {
							pending[wtString(payload, "call_id")] = match[1]
						}
					}
				}
			}
			if typ == "response_item" && wtString(payload, "type") == "function_call_output" {
				// The native exec wrapper records exit code text. An omitted result never proves execution success.
				output := wtString(payload, "output")
				callID := wtString(payload, "call_id")
				if command, ok := commands[callID]; ok {
					command.Outcome = wtCodexCommandOutcome(output)
					command.Sources = append(command.Sources, source)
					t.Commands = append(t.Commands, command)
					delete(commands, callID)
				}
				if wtCodexCommandOutcome(output) == "success" {
					if id := pending[wtString(payload, "call_id")]; id != "" {
						observed = appendUniqueTranscript(observed, id)
					}
				}
			}
			if typ == "event_msg" && wtString(payload, "type") == "token_count" {
				info := wtMap(payload, "info")
				usage := wtMap(info, "total_token_usage")
				semantics := "cumulative"
				if len(usage) == 0 {
					usage = wtMap(info, "last_token_usage")
					semantics = "delta"
				}
				if len(usage) > 0 {
					usageModel := wtString(info, "model")
					if usageModel == "" {
						usageModel = model
					}
					u := wtUsage(usage, source, semantics, usageModel)
					u.Effort = effort
					t.Usage = append(t.Usage, u)
				}
			}
		} else {
			if typ == "user" && !wtBool(r, "isMeta") && !wtBool(r, "isSidechain") && wtString(r, "userType") != "external" {
				if _, ok := message["content"].(string); ok {
					human++
				} else {
					for _, block := range wtBlocks(message["content"]) {
						if wtString(block, "type") == "text" {
							human++
							break
						}
					}
				}
			}
			if typ == "assistant" {
				if usage := wtMap(message, "usage"); len(usage) > 0 {
					usageID := wtString(message, "id")
					if usageID == "" {
						usageID = source.EventID
					}
					if !seenUsage[usageID] {
						seenUsage[usageID] = true
						u := wtUsage(usage, source, "delta", wtString(message, "model"))
						u.ID = usageID
						t.Usage = append(t.Usage, u)
					}
				}
			}
			for _, block := range wtBlocks(message["content"]) {
				if wtString(block, "type") == "tool_use" && wtString(block, "name") == "Bash" {
					input := wtMap(block, "input")
					commands[wtString(block, "id")] = wtCommand(wtString(input, "command"), wtString(block, "id"), *t, source, allowed)
					if match := transcriptCommandPattern.FindStringSubmatch(wtString(input, "command")); len(match) > 1 && allowed[match[1]] {
						pending[wtString(block, "id")] = match[1]
					}
				}
				if wtString(block, "type") == "tool_result" {
					if command, ok := commands[wtString(block, "tool_use_id")]; ok {
						command.Outcome = "unknown"
						if failed, exists := block["is_error"].(bool); exists {
							if failed {
								command.Outcome = "failure"
							} else {
								command.Outcome = "success"
							}
						}
						command.Sources = append(command.Sources, source)
						t.Commands = append(t.Commands, command)
						delete(commands, wtString(block, "tool_use_id"))
					}
				}
				if failed, known := block["is_error"].(bool); wtString(block, "type") == "tool_result" && known && !failed {
					if id := pending[wtString(block, "tool_use_id")]; id != "" {
						observed = appendUniqueTranscript(observed, id)
					}
				}
			}
		}
	}
	commandIDs := make([]string, 0, len(commands))
	for id := range commands {
		commandIDs = append(commandIDs, id)
	}
	sort.Strings(commandIDs)
	for _, id := range commandIDs {
		t.Commands = append(t.Commands, commands[id])
	}
	if err := scanner.Err(); err != nil {
		t.Complete = false
		t.Diagnostics = append(t.Diagnostics, "record reader limit/error")
	}
	if supported == 0 {
		t.Complete = false
		t.Diagnostics = append(t.Diagnostics, "no supported transcript records")
	}
	if records == 0 {
		t.Complete = false
		t.Diagnostics = append(t.Diagnostics, "no readable transcript records")
	}
	t.TaskIDs = candidates
	if len(candidates) > 0 {
		t.Attribution = WorkMeasurementAttribution{State: "candidate", Basis: "textual_task_mention", Confidence: "heuristic"}
	}
	if len(observed) > 0 {
		t.TaskIDs = appendUniqueTranscript(candidates, observed...)
		t.Attribution = WorkMeasurementAttribution{State: "partially_linked", Basis: "observed_structured_command", Confidence: "observed"}
	}
	if len(competingTaskIDs) > 1 {
		t.Attribution.State = "ambiguous"
		t.Diagnostics = append(t.Diagnostics, "multiple tasks; session usage remains unallocated")
	}
	if t.ParentSessionID != "" {
		for i := range t.Usage {
			t.Usage[i].Accounting = "unknown"
		}
		t.Diagnostics = append(t.Diagnostics, "child session; parent overlap unknown")
	}
	t.HumanTurns = WorkMeasurementValue{Value: &human, Availability: "observed", Sources: t.Sources}
	if supported == 0 || records == 0 {
		t.HumanTurns.Value = nil
		t.HumanTurns.Availability = "unknown"
	}
	if !t.Complete && t.HumanTurns.Value != nil {
		t.HumanTurns.Availability = "partial"
	}
	return competingTaskIDs
}
func wtUsage(raw map[string]any, source WorkMeasurementSource, semantics, model string) WorkMeasurementUsage {
	value := func(keys ...string) WorkMeasurementValue {
		for _, key := range keys {
			if n, ok := raw[key].(float64); ok && n >= 0 {
				return WorkMeasurementValue{Value: &n, Availability: "observed", Sources: []WorkMeasurementSource{source}}
			}
		}
		return WorkMeasurementValue{Availability: "unknown", Reason: "not recorded", Sources: []WorkMeasurementSource{source}}
	}
	return WorkMeasurementUsage{ID: source.EventID, Scope: "session", Semantics: semantics, Accounting: "unknown", Model: model, InputTokens: value("input_tokens"), OutputTokens: value("output_tokens"), TotalTokens: value("total_tokens"), CachedInputTokens: value("cached_input_tokens", "cache_read_input_tokens"), Sources: []WorkMeasurementSource{source}, UnknownFields: raw}
}
func wtString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok {
			return s
		}
	}
	return ""
}
func wtMap(m map[string]any, key string) map[string]any { v, _ := m[key].(map[string]any); return v }
func wtBool(m map[string]any, key string) bool          { v, _ := m[key].(bool); return v }
func wtBlocks(v any) []map[string]any {
	var out []map[string]any
	items, _ := v.([]any)
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
func appendUniqueTranscript(ids []string, extra ...string) []string {
	for _, id := range extra {
		found := false
		for _, existing := range ids {
			if existing == id {
				found = true
				break
			}
		}
		if !found {
			ids = append(ids, id)
		}
	}
	return ids
}

func wtCommand(cmd, id string, t WorkMeasurementTranscript, source WorkMeasurementSource, allowed map[string]bool) WorkMeasurementCommandObservation {
	kind := ""
	task := ""
	intent := strings.TrimSpace(cmd)
	normalized := strings.TrimPrefix(strings.TrimPrefix(intent, "rtk proxy "), "rtk ")
	if strings.HasPrefix(normalized, "tusker ") {
		kind = "tusker"
		if strings.HasPrefix(normalized, "tusker done ") {
			kind = "closeout"
		}
		if m := transcriptCommandPattern.FindStringSubmatch(intent); len(m) > 1 {
			task = m[1]
		}
	}
	for _, prefix := range []string{"go test ", "cargo test", "npm test", "pytest", "make test"} {
		if strings.HasPrefix(normalized, prefix) {
			kind = "verification"
		}
	}
	if !allowed[task] {
		task = ""
	}
	return WorkMeasurementCommandObservation{ID: t.Provider + ":" + t.SessionID + ":" + id, ProjectID: t.ProjectID, TaskID: task, Intent: intent, Kind: kind, Outcome: "unknown", Sources: []WorkMeasurementSource{source}}
}
func wtCodexCommandOutcome(output string) string {
	var result map[string]any
	if json.Unmarshal([]byte(output), &result) == nil {
		if code, ok := result["exit_code"].(float64); ok {
			if code == 0 {
				return "success"
			}
			return "failure"
		}
	}
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(line, "Process exited with code ") {
			if strings.TrimPrefix(line, "Process exited with code ") == "0" {
				return "success"
			}
			return "failure"
		}
	}
	return "unknown"
}
