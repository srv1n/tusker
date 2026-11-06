package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const attemptSnapshotSchema = "tusker.attempt-input-snapshot/v1"
const attemptSnapshotFileLimit = 1 << 20
const attemptSnapshotTotalLimit = 8 << 20
const attemptSnapshotInputLimit = 128

type attemptInputIdentity struct {
	Kind           string `json:"kind"`
	Reference      string `json:"reference"`
	SHA256         string `json:"sha256,omitempty"`
	SizeBytes      int64  `json:"size_bytes,omitempty"`
	MissingReason  string `json:"missing_reason,omitempty"`
	BytesPreserved bool   `json:"bytes_preserved"`
}

type attemptInputSnapshot struct {
	Schema         string                 `json:"schema"`
	ProjectID      string                 `json:"project_id"`
	TaskID         string                 `json:"task_id"`
	AttemptID      string                 `json:"attempt_id"`
	Mode           string                 `json:"mode"`
	CapturedAt     string                 `json:"captured_at"`
	Configuration  map[string]string      `json:"configuration"`
	RepositoryHead string                 `json:"repository_head"`
	Inputs         []attemptInputIdentity `json:"inputs"`
	Environment    map[string]string      `json:"environment"`
	Complete       bool                   `json:"complete"`
	ReplayEligible bool                   `json:"replay_eligible"`
	MissingReasons []string               `json:"missing_reasons"`
}

func attemptSnapshotPath(promptPath string) string {
	return strings.TrimSuffix(promptPath, ".prompt.md") + ".input-snapshot.json"
}

func snapshotDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Reads never follow symlinks, retain bytes, or exceed the per-input bound.
// Rechecking both the opened file and name detects replacement during capture.
func snapshotFileIdentity(kind, reference, path string, remaining *int64, afterRead func()) attemptInputIdentity {
	return snapshotFileIdentityWithFS(kind, reference, path, remaining, afterRead, os.Lstat, func(path string) (*os.File, error) {
		return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	})
}

func snapshotRootedFileIdentity(kind, reference, path, root string, remaining *int64) attemptInputIdentity {
	handle, err := os.OpenRoot(root)
	if err != nil {
		return attemptInputIdentity{Kind: kind, Reference: reference, MissingReason: "outside_allowed_input_roots_or_unresolvable"}
	}
	defer handle.Close()
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return attemptInputIdentity{Kind: kind, Reference: reference, MissingReason: "outside_allowed_input_roots_or_unresolvable"}
	}
	return snapshotFileIdentityWithFS(kind, reference, rel, remaining, nil, handle.Lstat, func(path string) (*os.File, error) {
		return handle.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	})
}

func snapshotFileIdentityWithFS(kind, reference, path string, remaining *int64, afterRead func(), lstat func(string) (os.FileInfo, error), open func(string) (*os.File, error)) attemptInputIdentity {
	id := attemptInputIdentity{Kind: kind, Reference: reference}
	before, err := lstat(path)
	if err != nil {
		id.MissingReason = "unreadable_or_missing"
		return id
	}
	if !before.Mode().IsRegular() {
		id.MissingReason = "symlink_or_nonregular_excluded"
		return id
	}
	if before.Size() > attemptSnapshotFileLimit || before.Size() > *remaining {
		id.MissingReason = "size_bound_exceeded"
		return id
	}
	f, err := open(path)
	if err != nil {
		id.MissingReason = "unreadable_or_missing"
		return id
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		id.MissingReason = "changed_during_capture"
		return id
	}
	data, err := io.ReadAll(io.LimitReader(f, before.Size()+1))
	*remaining -= int64(len(data))
	if err != nil {
		id.MissingReason = "read_failed"
		return id
	}
	if afterRead != nil {
		afterRead()
	}
	after, err := lstat(path)
	final, statErr := f.Stat()
	if err != nil || statErr != nil || !os.SameFile(before, after) || !before.ModTime().Equal(final.ModTime()) || before.Size() != final.Size() || int64(len(data)) != before.Size() {
		id.MissingReason = "changed_during_capture"
		return id
	}
	id.SHA256, id.SizeBytes = snapshotDigest(data), int64(len(data))
	return id
}

// Repository-derived inputs may only resolve inside an explicit input root.
// Canonicalizing the parent catches intermediate symlinks; the leaf is still
// checked/opened with no-follow by snapshotFileIdentity.
func snapshotPathContained(root, path string) bool {
	if root == "" {
		return false
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	canonicalRoot, err = filepath.Abs(canonicalRoot)
	if err != nil {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return false
	}
	parent, err = filepath.Abs(parent)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(canonicalRoot, filepath.Join(parent, filepath.Base(path)))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Apply the same canonical private-folder precedence as provider access before
// each content read, including verification reads and symlink aliases.
func snapshotPrivatePathReason(path string, privateFolders []string) string {
	if len(privateFolders) == 0 {
		return ""
	}
	canonical, err := canonicalAccessPath(path, false)
	if err != nil {
		return "private_path_unresolvable"
	}
	for _, private := range privateFolders {
		resolved, err := canonicalAccessPath(private, false)
		if err != nil {
			return "private_path_unresolvable"
		}
		if accessPathContains(resolved, canonical) {
			return "private_folder_excluded"
		}
	}
	return ""
}

func snapshotInputIdentity(kind, ref, path, root string, privateFolders []string, remaining *int64) attemptInputIdentity {
	excluded := func(reason string) attemptInputIdentity {
		return attemptInputIdentity{Kind: kind, Reference: "excluded:" + snapshotDigest([]byte(ref)), MissingReason: reason}
	}
	if reason := snapshotPrivatePathReason(path, privateFolders); reason != "" {
		return excluded(reason)
	}
	var id attemptInputIdentity
	if root != "" {
		id = snapshotRootedFileIdentity(kind, ref, path, root, remaining)
	} else {
		id = snapshotFileIdentity(kind, ref, path, remaining, nil)
	}
	if reason := snapshotPrivatePathReason(path, privateFolders); reason != "" {
		return excluded(reason)
	}
	return id
}

type snapshotBoundedOutput struct {
	bytes.Buffer
	exceeded bool
}

func (b *snapshotBoundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if b.Len()+n > attemptSnapshotFileLimit {
		b.exceeded = true
		return 0, fmt.Errorf("snapshot output bound")
	}
	return b.Buffer.Write(p)
}
func snapshotGit(root string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	var out snapshotBoundedOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

// Metadata is deliberately conservative: unknown provider-loaded instructions,
// environment values, and unpreserved dirty bytes always prevent faithful replay.
func captureAttemptInputSnapshot(req StartRequest, mode string, note Note) (attemptInputSnapshot, error) {
	contract, _ := json.Marshal(note.Data)
	policy, _ := json.Marshal(struct {
		Codex          CodexPolicy
		PrivateFolders []string
		Budget         map[string]any
	}{req.CodexPolicy, req.PrivateFolders, req.Budget})
	argv, _ := json.Marshal(req.CommandArgv)
	s := attemptInputSnapshot{Schema: attemptSnapshotSchema, ProjectID: req.ProjectID, TaskID: req.ItemID, AttemptID: req.AttemptID, Mode: mode, CapturedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Configuration:  map[string]string{"task_data_sha256": snapshotDigest(contract), "profile": req.RunnerProfile, "harness": req.RunnerHarness, "model": req.RunnerModel, "effort": req.RunnerEffort, "executable_fingerprint": req.CommandExecutableFP, "policy_sha256": snapshotDigest(policy), "argv_sha256": snapshotDigest(argv), "command_sha256": snapshotDigest([]byte(req.Command)), "search_path_sha256": snapshotDigest([]byte(req.CommandSearchPath)), "workspace_sha256": snapshotDigest([]byte(req.WorkingDir))},
		Environment:    map[string]string{"os": runtime.GOOS, "arch": runtime.GOARCH, "go_version": runtime.Version()},
		MissingReasons: []string{"environment_values_intentionally_excluded", "provider_loaded_instructions_not_enumerated", "input_bytes_not_preserved"}}
	remaining := int64(attemptSnapshotTotalLimit)
	var capturedPaths []string
	var capturedRoots []string
	add := func(kind, ref, path string) {
		if len(s.Inputs) >= attemptSnapshotInputLimit {
			if len(s.MissingReasons) == 0 || s.MissingReasons[len(s.MissingReasons)-1] != "input_count_bound_exceeded" {
				s.MissingReasons = append(s.MissingReasons, "input_count_bound_exceeded")
			}
			return
		}
		allowed := true
		inputRoot := ""
		switch kind {
		case "governing_document":
			allowed = snapshotPathContained(req.RepoRoot, path) || snapshotPathContained(req.VaultPath, path)
			if snapshotPathContained(req.RepoRoot, path) {
				inputRoot = req.RepoRoot
			} else {
				inputRoot = req.VaultPath
			}
		case "declared_input", "dirty_tracked", "instruction_or_dependency":
			inputRoot = firstNonEmpty(req.WorkingDir, req.RepoRoot)
			allowed = snapshotPathContained(inputRoot, path)
		}
		if !allowed {
			s.Inputs = append(s.Inputs, attemptInputIdentity{Kind: kind, Reference: "excluded:" + snapshotDigest([]byte(ref)), MissingReason: "outside_allowed_input_roots_or_unresolvable"})
			capturedPaths = append(capturedPaths, "")
			capturedRoots = append(capturedRoots, "")
			s.MissingReasons = append(s.MissingReasons, kind+":outside_allowed_input_roots_or_unresolvable")
			return
		}
		id := snapshotInputIdentity(kind, ref, path, inputRoot, req.PrivateFolders, &remaining)
		// Recheck resolution after the read as well, so a parent changed during
		// capture cannot leave a successful external content identity behind.
		stillAllowed := true
		switch kind {
		case "governing_document":
			stillAllowed = snapshotPathContained(req.RepoRoot, path) || snapshotPathContained(req.VaultPath, path)
		case "declared_input", "dirty_tracked", "instruction_or_dependency":
			stillAllowed = snapshotPathContained(firstNonEmpty(req.WorkingDir, req.RepoRoot), path)
		}
		if !stillAllowed {
			id.SHA256 = ""
			id.Reference = "excluded:" + snapshotDigest([]byte(ref))
			id.MissingReason = "input_root_changed_during_capture"
		}
		s.Inputs = append(s.Inputs, id)
		capturedPaths = append(capturedPaths, path)
		capturedRoots = append(capturedRoots, inputRoot)
		if id.MissingReason != "" {
			s.MissingReasons = append(s.MissingReasons, kind+":"+id.MissingReason)
		}
	}
	for _, key := range []string{"profile", "harness", "model", "effort", "executable_fingerprint"} {
		if s.Configuration[key] == "" {
			s.MissingReasons = append(s.MissingReasons, "configuration_"+key+"_unknown")
		}
	}
	add("prompt", "attempt_prompt", req.PromptPath)
	add("task_contract", "task_contract", req.NotePath)
	root := firstNonEmpty(req.WorkingDir, req.RepoRoot)
	for _, ref := range normalizeList(note.Data["spec_refs"]) {
		resolved := v7CleanSpecRef(ref)
		if id := v7SpecRefDecisionID(resolved); id != "" {
			resolved = filepath.Join(req.VaultPath, "work", "decisions", id+".md")
		}
		path := resolved
		if !filepath.IsAbs(path) {
			path = filepath.Join(req.RepoRoot, path)
		}
		add("governing_document", ref, path)
	}
	// Only known instruction and dependency files, never a home-directory crawl.
	for _, name := range []string{"AGENTS.md", "CLAUDE.md", "go.mod", "go.sum", "Cargo.toml", "Cargo.lock", "package.json", "package-lock.json", "uv.lock", "pyproject.toml"} {
		path := filepath.Join(root, name)
		if _, err := os.Lstat(path); err == nil {
			add("instruction_or_dependency", name, path)
		}
	}
	head, err := snapshotGit(root, "rev-parse", "HEAD")
	if err != nil {
		s.MissingReasons = append(s.MissingReasons, "repository_head_unavailable")
	} else {
		s.RepositoryHead = strings.TrimSpace(head)
	}
	status, err := snapshotGit(root, "status", "--porcelain=v1", "-z", "--untracked-files=no")
	if err != nil {
		s.MissingReasons = append(s.MissingReasons, "dirty_inventory_unavailable")
	} else {
		entries := strings.Split(status, "\x00")
		for i := 0; i < len(entries); i++ {
			entry := entries[i]
			if len(entry) < 4 {
				continue
			}
			path := entry[3:]
			add("dirty_tracked", filepath.ToSlash(path), filepath.Join(root, path))
			if strings.ContainsAny(entry[:2], "RC") {
				i++
			}
		}
	}
	// Exact declared files may include relevant untracked inputs. Directories are
	// excluded rather than recursively collecting arbitrary untracked content.
	for _, ref := range normalizeList(note.Data["owned_paths"]) {
		path := filepath.Clean(filepath.Join(root, ref))
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			s.MissingReasons = append(s.MissingReasons, "owned_path_outside_workspace_excluded")
			continue
		}
		add("declared_input", filepath.ToSlash(rel), path)
	}
	s.MissingReasons = append(s.MissingReasons, "untracked_inputs_not_enumerated")
	endHead, endErr := snapshotGit(root, "rev-parse", "HEAD")
	endStatus, statusErr := snapshotGit(root, "status", "--porcelain=v1", "-z", "--untracked-files=no")
	if endErr != nil || statusErr != nil || endHead != head || endStatus != status {
		s.MissingReasons = append(s.MissingReasons, "repository_changed_during_capture")
	}
	// Revalidate earlier files too: a later read may have overlapped an edit.
	verifyRemaining := int64(attemptSnapshotTotalLimit)
	for i, path := range capturedPaths {
		original := s.Inputs[i]
		if original.SHA256 == "" {
			continue
		}
		checked := snapshotInputIdentity(original.Kind, original.Reference, path, capturedRoots[i], req.PrivateFolders, &verifyRemaining)
		if checked.MissingReason == "private_folder_excluded" || checked.MissingReason == "private_path_unresolvable" {
			s.Inputs[i] = checked
			s.MissingReasons = append(s.MissingReasons, original.Kind+":"+checked.MissingReason)
		} else if checked.SHA256 != original.SHA256 {
			s.Inputs[i].SHA256 = ""
			s.Inputs[i].MissingReason = "changed_during_capture"
			s.MissingReasons = append(s.MissingReasons, original.Kind+":changed_during_capture")
		}
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return s, err
	}
	f, err := os.OpenFile(attemptSnapshotPath(req.PromptPath), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return s, err
	}
	_, err = f.Write(append(data, '\n'))
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	return s, err
}

func recordAttemptInputSnapshot(req StartRequest, mode string, note Note) {
	s, err := captureAttemptInputSnapshot(req, mode, note)
	if err != nil {
		fmt.Fprintf(os.Stderr, "attempt input snapshot capture failed for %s; replay ineligible: %v\n", req.AttemptID, err)
		return
	}
	if !s.Complete {
		fmt.Fprintf(os.Stderr, "attempt input snapshot incomplete for %s; replay ineligible (%d missing/excluded inputs)\n", req.AttemptID, len(s.MissingReasons))
	}
}

// Capture is observational: a failure never retries, skips, or duplicates the
// already-authorized provider call. Lease admission remains with dispatchRun.
func withAttemptInputSnapshot(req StartRequest, mode string, note Note, invoke func() (*StartResult, error)) (*StartResult, error) {
	recordAttemptInputSnapshot(req, mode, note)
	return invoke()
}
