package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

type RuntimeStore struct {
	db        *sql.DB
	stateRoot string
	// rebindProjectAfterUpdate is a test seam for proving that a failed
	// persistence step rolls the complete registry mutation back.
	rebindProjectAfterUpdate func(*sql.Tx) error
	// projectAutomationAfterUpdate is the same seam for Background-work
	// toggles: a failed audit write must roll the enable/disable back so a
	// failed write can never report success.
	projectAutomationAfterUpdate func(*sql.Tx) error
	// providerObservationBeforePersist is a test seam proving provider child
	// identity rolls back with the receipt/observation transaction.
	providerObservationBeforePersist func(*sql.Tx) error
}

type GateLedgerEntry struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	TreeHash  string `json:"tree_hash"`
	Command   string `json:"command"`
	Profile   string `json:"profile"`
	// Toolchain is the deterministic fingerprint of the executables and
	// versions that produced this proof. An empty value is legacy evidence and
	// intentionally never satisfies a toolchain-bound lookup.
	Toolchain  string `json:"toolchain"`
	Host       string `json:"host"`
	DurationMS int64  `json:"duration_ms"`
	PassedAt   string `json:"passed_at"`
	// ProviderReceipt is the certified lifecycle identity for a green full
	// promotion gate. It is intentionally structured rather than an artifact
	// annotation, so reuse can be tied to the provider's measured scope.
	ProviderReceipt *GateProviderReceipt `json:"provider_receipt,omitempty"`
}

type GateProviderReceipt struct {
	Schema                string `json:"schema"`
	Outcome               string `json:"outcome"`
	ProjectID             string `json:"project_id"`
	DepartureID           string `json:"departure_id"`
	RequestDigest         string `json:"request_digest"`
	CandidateDigest       string `json:"candidate_digest"`
	CommandDigest         string `json:"command_digest"`
	Profile               string `json:"profile"`
	ProviderProfile       string `json:"provider_profile"`
	Toolchain             string `json:"toolchain"`
	ProviderDigest        string `json:"provider_digest"`
	ProviderClosureDigest string `json:"provider_closure_digest"`
	ClientDigest          string `json:"client_digest"`
	LifecycleID           string `json:"lifecycle_id"`
	ReceiptDigest         string `json:"receipt_digest"`
	RuntimeDigest         string `json:"runtime_digest"`
	PolicyDigest          string `json:"policy_digest"`
	AttestationDigest     string `json:"attestation_digest"`
	ImageOrVMID           string `json:"image_or_vm_id"`
	CapabilitiesDigest    string `json:"capabilities_digest"`
	ContainmentDigest     string `json:"containment_digest"`
	CleanupDigest         string `json:"cleanup_digest"`
	ResultDigest          string `json:"result_digest"`
	OutputDigest          string `json:"output_digest"`
	CleanupCertified      bool   `json:"cleanup_certified"`
}

func (s *RuntimeStore) LatestGateLedgerBefore(projectID, command, profile, toolchain, before string) (*GateLedgerEntry, error) {
	var entry GateLedgerEntry
	if strings.TrimSpace(toolchain) == "" {
		return nil, nil
	}
	var receiptJSON string
	err := s.queryRowScan(`SELECT id, project_id, tree_hash, command, profile, toolchain, host, duration_ms, passed_at, provider_receipt_json FROM gate_ledger WHERE project_id = ? AND command = ? AND profile = ? AND toolchain = ? AND passed_at < ? ORDER BY passed_at DESC LIMIT 1`, []any{projectID, command, profile, toolchain, before}, &entry.ID, &entry.ProjectID, &entry.TreeHash, &entry.Command, &entry.Profile, &entry.Toolchain, &entry.Host, &entry.DurationMS, &entry.PassedAt, &receiptJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := decodeGateProviderReceipt(receiptJSON, &entry); err != nil {
		return nil, err
	}
	return &entry, nil
}

// LatestCompleteGateLedgerBefore returns the newest tree for which every
// command in the declared full gate has a green ledger entry before `before`.
func (s *RuntimeStore) LatestCompleteGateLedgerBefore(projectID string, commands []string, profile, toolchain, before string) (*GateLedgerEntry, error) {
	cutoff, err := time.Parse(time.RFC3339Nano, before)
	if err != nil {
		return nil, err
	}
	need := map[string]bool{}
	for _, command := range commands {
		if command = strings.TrimSpace(command); command != "" {
			need[command] = true
		}
	}
	if len(need) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(toolchain) == "" {
		return nil, nil
	}
	rows, err := s.query(`SELECT id, project_id, tree_hash, command, profile, toolchain, host, duration_ms, passed_at, provider_receipt_json FROM gate_ledger WHERE project_id = ? AND profile = ? AND toolchain = ?`, projectID, profile, toolchain)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type bucket struct {
		seen   map[string]bool
		latest GateLedgerEntry
		at     time.Time
	}
	buckets := map[string]*bucket{}
	for rows.Next() {
		var entry GateLedgerEntry
		var receiptJSON string
		if err := rows.Scan(&entry.ID, &entry.ProjectID, &entry.TreeHash, &entry.Command, &entry.Profile, &entry.Toolchain, &entry.Host, &entry.DurationMS, &entry.PassedAt, &receiptJSON); err != nil {
			return nil, err
		}
		if err := decodeGateProviderReceipt(receiptJSON, &entry); err != nil {
			return nil, err
		}
		at, parseErr := time.Parse(time.RFC3339Nano, entry.PassedAt)
		if parseErr != nil || !at.Before(cutoff) || !need[entry.Command] {
			continue
		}
		b := buckets[entry.TreeHash]
		if b == nil {
			b = &bucket{seen: map[string]bool{}}
			buckets[entry.TreeHash] = b
		}
		b.seen[entry.Command] = true
		if at.After(b.at) {
			b.latest, b.at = entry, at
		}
	}
	var best *bucket
	for _, b := range buckets {
		if len(b.seen) != len(need) {
			continue
		}
		if best == nil || b.at.After(best.at) {
			best = b
		}
	}
	if best == nil {
		return nil, nil
	}
	return &best.latest, nil
}

type BatchGateRun struct {
	ID           string `json:"id"`
	ProjectID    string `json:"project_id"`
	TreeHash     string `json:"tree_hash"`
	Profile      string `json:"profile"`
	CommandsJSON string `json:"commands_json"`
	Status       string `json:"status"`
	StartedAt    string `json:"started_at"`
	FinishedAt   string `json:"finished_at"`
	FirstFailure string `json:"first_failure"`
}

type ProjectHealth string

const (
	projectHealthHealthy  ProjectHealth = "healthy"
	projectHealthDegraded ProjectHealth = "degraded"
	projectHealthError    ProjectHealth = "error"
	projectHealthDisabled ProjectHealth = "disabled"
)

type RegisteredProject struct {
	ProjectID     string        `json:"project_id"`
	ProjectKey    string        `json:"project_key"`
	RepositoryKey string        `json:"repository_key"`
	Name          string        `json:"name"`
	RepoRoot      string        `json:"repo_root"`
	VaultRoot     string        `json:"vault_root"`
	WorkflowPath  string        `json:"workflow_path"`
	Enabled       bool          `json:"enabled"`
	Visible       bool          `json:"visible"`
	Health        ProjectHealth `json:"health"`
	LastPollAt    string        `json:"last_poll_at"`
	LastError     string        `json:"last_error"`
}

// ProjectNonTerminalRun is the deliberately narrow operator view used when a
// project rebind is fenced by durable runtime state. It exposes only stable
// identities needed by supported inspect/retire commands; runtime artifact
// paths, prompts, logs, sessions, and ownership details stay private.
type ProjectNonTerminalRun struct {
	ProjectID string `json:"project_id"`
	RunID     string `json:"run_id"`
	TaskID    string `json:"task_id"`
	Status    string `json:"status"`
	AttemptID string `json:"attempt_id"`
	Lane      string `json:"lane"`
	Outcome   string `json:"outcome"`
	// Runtime ownership fields are used only for the rebind safety fence. Keep
	// them out of the structured operator diagnostic: paths, session refs, and
	// process IDs are private runtime metadata.
	LeaseOwner    string `json:"-"`
	WorkspacePath string `json:"-"`
	SessionRef    string `json:"-"`
	ProcessPID    int    `json:"-"`
	ProcessPGID   int    `json:"-"`
}

type RunStatus struct {
	ProjectID            string                     `json:"project_id"`
	RecordID             string                     `json:"record_id"`
	ItemID               string                     `json:"item_id"`
	Runner               string                     `json:"runner"`
	RunnerProfile        string                     `json:"runner_profile"`
	RunnerHarness        string                     `json:"runner_harness"`
	RunnerModel          string                     `json:"runner_model"`
	RunnerEffort         string                     `json:"runner_effort"`
	RunnerFallbackReason string                     `json:"runner_fallback_reason,omitempty"`
	WorkerPolicyFP       string                     `json:"worker_policy_fingerprint"`
	ExecutePolicyFP      string                     `json:"execute_policy_fingerprint"`
	Lane                 string                     `json:"lane"`
	Weight               int                        `json:"weight,omitempty"`
	LeaseState           string                     `json:"lease_state"`
	LeaseOwner           string                     `json:"lease_owner"`
	LeaseGeneration      int                        `json:"lease_generation"`
	LeaseExpiresAt       string                     `json:"lease_expires_at"`
	LeaseHost            string                     `json:"lease_host"`
	AttemptOutcome       string                     `json:"attempt_outcome"`
	ActiveAttemptID      string                     `json:"active_attempt_id"`
	WorkspacePath        string                     `json:"workspace_path"`
	SessionRef           string                     `json:"session_ref"`
	CloudTaskID          string                     `json:"cloud_task_id"`
	CloudStatus          string                     `json:"cloud_status"`
	CloudEnvironmentID   string                     `json:"cloud_environment_id"`
	CloudAttemptNumber   int                        `json:"cloud_attempt_number"`
	PullRequestURL       string                     `json:"pull_request_url"`
	ApplyRef             string                     `json:"apply_ref"`
	LogsSummary          string                     `json:"logs_summary"`
	FinalSummary         string                     `json:"final_summary"`
	ProcessPID           int                        `json:"process_pid"`
	ProcessPGID          int                        `json:"process_pgid"`
	ProcessStartedAt     string                     `json:"process_started_at"`
	PromptPath           string                     `json:"prompt_path"`
	EventSinkPath        string                     `json:"event_sink_path"`
	RawLogPath           string                     `json:"raw_log_path"`
	StatusPath           string                     `json:"status_path"`
	WorkRevision         int                        `json:"work_revision"`
	AttemptCount         int                        `json:"attempt_count"`
	NextRetryAt          string                     `json:"next_retry_at"`
	LastError            string                     `json:"last_error"`
	ReasonCode           string                     `json:"reason_code,omitempty"`
	Infrastructure       *RunnerInfrastructureBlock `json:"infrastructure,omitempty"`
	LastEventAt          string                     `json:"last_event_at"`
	FirstEventAt         string                     `json:"first_event_at"`
	LastHeartbeatAt      string                     `json:"last_heartbeat_at"`
	Terminal             bool                       `json:"terminal"`
	StartedAt            string                     `json:"started_at"`
	UpdatedAt            string                     `json:"updated_at"`
	// HandRun records, per RUN, whether this claim was made by hand in a live
	// interactive session rather than handed out by the automation daemon. It is
	// stamped once at claim time (ClaimRunLease) and preserved by later upserts,
	// so a historical row keeps the origin of the claim that produced it even
	// after the same task is later re-claimed by a different origin.
	HandRun bool `json:"hand_run"`
	// HandRunStamped is true when the hand_run column carried an explicit value
	// (i.e. the run was claimed after the field existed). When false the origin is
	// unknown and callers fall back to the legacy task-keyed marker file.
	HandRunStamped bool `json:"-"`
}

type RunAuthorization struct {
	ProjectID                         string `json:"project_id"`
	RecordID                          string `json:"record_id"`
	LeaseGeneration                   int    `json:"lease_generation"`
	AttemptID                         string `json:"attempt_id,omitempty"`
	Source                            string `json:"source"`
	Actor                             string `json:"actor"`
	Trigger                           string `json:"trigger"`
	ProjectAutomationEnabled          bool   `json:"project_automation_enabled"`
	CreatedAt                         string `json:"created_at"`
	DirectiveWaveID                   string `json:"-"`
	DirectiveAuthorizationFingerprint string `json:"-"`
	DirectiveWaveAuthorizedAt         string `json:"-"`
}

// RunDirective is a durable, human-authorized request for the resident daemon
// to execute one named task once. It is deliberately separate from a lease:
// only the daemon may consume it into a normal claim/attempt.
type RunDirective struct {
	ProjectID                string `json:"project_id"`
	RecordID                 string `json:"record_id"`
	Actor                    string `json:"actor"`
	CreatedAt                string `json:"created_at"`
	ExpiresAt                string `json:"expires_at"`
	State                    string `json:"state"`
	Reason                   string `json:"reason"`
	WaveID                   string `json:"wave_id,omitempty"`
	AuthorizationFingerprint string `json:"authorization_fingerprint,omitempty"`
	WaveAuthorizedAt         string `json:"wave_authorized_at,omitempty"`
}

type waveExecutionScope struct {
	WaveID                   string `json:"wave_id"`
	AuthorizationFingerprint string `json:"authorization_fingerprint"`
	WaveAuthorizedAt         string `json:"wave_authorized_at"`
	ExpiresAt                string `json:"expires_at"`
	EnabledProjectPolling    bool   `json:"enabled_project_polling"`
}

func waveExecutionScopeKey(projectID, waveID string) string {
	return "wave_execute_scope:" + projectID + ":" + waveID
}

func hasActiveWavePollingScopeTx(tx *sql.Tx, projectID, excludeKey string, now time.Time) (bool, error) {
	prefix := "wave_execute_scope:" + projectID + ":"
	rows, err := tx.Query(`SELECT key, value FROM daemon_settings WHERE substr(key, 1, ?) = ?`, len(prefix), prefix)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, raw string
		if err := rows.Scan(&key, &raw); err != nil {
			return false, err
		}
		if key == excludeKey {
			continue
		}
		var scope waveExecutionScope
		if json.Unmarshal([]byte(raw), &scope) != nil || !scope.EnabledProjectPolling {
			continue
		}
		expiresAt, err := time.Parse(time.RFC3339Nano, scope.ExpiresAt)
		if err == nil && expiresAt.After(now) {
			return true, nil
		}
	}
	return false, rows.Err()
}

type RunIdentityMetadata struct {
	ProjectID     string `json:"project_id"`
	RecordID      string `json:"record_id"`
	RepoRoot      string `json:"registered_repo_path"`
	WorkspacePath string `json:"workspace_path"`
	WorkspaceMode string `json:"workspace_mode"`
	Runner        string `json:"runner"`
	Branch        string `json:"branch,omitempty"`
	Head          string `json:"head,omitempty"`
	CreatedAt     string `json:"created_at"`
}

type RunAttempt struct {
	AttemptID              string
	ProjectID              string
	RecordID               string
	ItemID                 string
	Runner                 string
	Lane                   string
	WorkerPolicyFP         string
	WorkRevision           int
	WorkspacePath          string
	SessionRef             string
	ParentAttemptID        string
	ChildType              string
	BranchName             string
	MergeRule              string
	FanoutGroup            string
	CloudTaskID            string
	ProviderIdempotencyKey string
	ExternalThreadCap      int `json:"-"`
	// ExecutionWaveID parents a daemon claim's execution record under its wave
	// root; it is claim input only and is not persisted on the attempt row.
	ExecutionWaveID    string `json:"-"`
	CloudStatus        string
	CloudEnvironmentID string
	CloudAttemptNumber int
	PullRequestURL     string
	ApplyRef           string
	LogsSummary        string
	FinalSummary       string
	EndStateJSON       string      `json:"-"`
	EndState           RunEndState `json:"end_state,omitempty"`
	EndStateInvalid    bool        `json:"end_state_invalid,omitempty"`
	EndStateError      string      `json:"end_state_error,omitempty"`
	Outcome            string
	ExitCode           int
	TurnsUsed          int
	PromptPath         string
	EventSinkPath      string
	RawLogPath         string
	StatusPath         string
	ProcessPID         int
	LastError          string
	ReasonCode         string `json:"reason_code,omitempty"`
	StartedAt          string
	FinishedAt         string
}

// ReviewResult is the sole durable reviewer lifecycle output. It is keyed by
// the reviewed task revision and reviewer attempt, so prose and process exit
// cannot be mistaken for acceptance.
type ReviewResult struct {
	Schema              string                   `json:"schema"`
	ProjectID           string                   `json:"project_id"`
	TaskID              string                   `json:"task_id"`
	TaskStateRev        string                   `json:"task_state_rev"`
	WorkRevision        int                      `json:"work_revision"`
	ImplementationSHA   string                   `json:"implementation_sha"`
	AttemptID           string                   `json:"attempt_id"`
	Actor               string                   `json:"actor"`
	Runner              string                   `json:"runner"`
	RunnerProfile       string                   `json:"runner_profile"`
	WorkerPolicyFP      string                   `json:"worker_policy_fingerprint"`
	Covers              []string                 `json:"covers"`
	ProofFingerprint    string                   `json:"proof_fingerprint"`
	GateFingerprint     string                   `json:"gate_fingerprint"`
	MaterialFingerprint string                   `json:"material_fingerprint,omitempty"`
	Verdict             string                   `json:"verdict"`
	Blocker             string                   `json:"blocker,omitempty"`
	Summary             string                   `json:"summary"`
	Findings            []string                 `json:"findings,omitempty"`
	ClosedFindings      []reviewerFindingClosure `json:"closed_findings,omitempty"`
	EvidenceRefs        []string                 `json:"evidence_refs,omitempty"`
	ResultRevision      string                   `json:"result_revision"`
	CreatedAt           string                   `json:"created_at"`
}

func (s *RuntimeStore) ReviewAttempt(attemptID string) (RunAttempt, error) {
	var attempt RunAttempt
	err := s.queryRowScan(`SELECT attempt_id, project_id, record_id, runner, lane, worker_policy_fingerprint, work_revision FROM attempts WHERE attempt_id = ?`, []any{attemptID}, &attempt.AttemptID, &attempt.ProjectID, &attempt.RecordID, &attempt.Runner, &attempt.Lane, &attempt.WorkerPolicyFP, &attempt.WorkRevision)
	return attempt, err
}

type RunEndState struct {
	Schema               string            `json:"schema"`
	Branch               string            `json:"branch"`
	HeadSHA              string            `json:"head_sha"`
	WorktreePath         string            `json:"worktree_path"`
	Dirty                bool              `json:"dirty"`
	MaterialFingerprint  string            `json:"material_fingerprint"`
	MaterialScope        []string          `json:"material_scope,omitempty"`
	GeneratedOutputScope []string          `json:"generated_output_scope,omitempty"`
	StrayPaths           []string          `json:"stray_paths,omitempty"`
	Overlaps             map[string]string `json:"overlaps,omitempty"`
	GateVerdicts         map[string]string `json:"gate_verdicts"`
	ReportedBranch       string            `json:"reported_branch,omitempty"`
	ReportedHeadSHA      string            `json:"reported_head_sha,omitempty"`
	Discrepancies        []string          `json:"discrepancies,omitempty"`
	CapturedAt           string            `json:"captured_at"`
}

type RuntimeApplyInput struct {
	ProjectID    string `json:"project_id"`
	RecordID     string `json:"record_id"`
	ItemID       string `json:"item_id"`
	Runner       string `json:"runner"`
	JobID        string `json:"job_id"`
	AttemptID    string `json:"attempt_id"`
	EventID      string `json:"event_id"`
	WorkRevision int    `json:"work_revision"`
	Path         string `json:"path"`
	RelPath      string `json:"rel_path"`
	Sha256       string `json:"sha256"`
	Kind         string `json:"kind"`
	CreatedAt    string `json:"created_at"`
}

type RunTurn struct {
	AttemptID       string `json:"attempt_id"`
	ProjectID       string `json:"project_id"`
	RecordID        string `json:"record_id"`
	TurnID          string `json:"turn_id"`
	TurnIndex       int    `json:"turn_index"`
	SessionRef      string `json:"session_ref"`
	Status          string `json:"status"`
	InputTokens     int    `json:"input_tokens"`
	OutputTokens    int    `json:"output_tokens"`
	TotalTokens     int    `json:"total_tokens"`
	LeaseGeneration int    `json:"lease_generation,omitempty"`
	StartedAt       string `json:"started_at"`
	CompletedAt     string `json:"completed_at"`
	LastEventAt     string `json:"last_event_at"`
	LastError       string `json:"last_error"`
	// Empty is historical/unknown. Explicit provider zero requires observed.
	InputTokensSource  string `json:"input_tokens_source,omitempty"`
	OutputTokensSource string `json:"output_tokens_source,omitempty"`
	TotalTokensSource  string `json:"total_tokens_source,omitempty"`
}

type SupervisorDecisionKind string

const (
	SupervisorDecisionContinueThread  SupervisorDecisionKind = "continue_thread"
	SupervisorDecisionContinueAttempt SupervisorDecisionKind = "continue_attempt"
	SupervisorDecisionResumeSession   SupervisorDecisionKind = "resume_session"
	SupervisorDecisionForkThread      SupervisorDecisionKind = "fork_thread"
	SupervisorDecisionNewBranch       SupervisorDecisionKind = "new_branch"
	SupervisorDecisionNewRevision     SupervisorDecisionKind = "new_revision"
	SupervisorDecisionRedrive         SupervisorDecisionKind = "redrive"
	SupervisorDecisionStopForAudit    SupervisorDecisionKind = "stop_for_audit"
	SupervisorDecisionStopForHuman    SupervisorDecisionKind = "stop_for_human"

	supervisorDecisionContinueThread  = string(SupervisorDecisionContinueThread)
	supervisorDecisionContinueAttempt = string(SupervisorDecisionContinueAttempt)
	supervisorDecisionResumeSession   = string(SupervisorDecisionResumeSession)
	supervisorDecisionForkThread      = string(SupervisorDecisionForkThread)
	supervisorDecisionNewBranch       = string(SupervisorDecisionNewBranch)
	supervisorDecisionNewRevision     = string(SupervisorDecisionNewRevision)
	supervisorDecisionRedrive         = string(SupervisorDecisionRedrive)
	supervisorDecisionStopForAudit    = string(SupervisorDecisionStopForAudit)
	supervisorDecisionStopForHuman    = string(SupervisorDecisionStopForHuman)
)

type RuntimeSupervisorDecision struct {
	DecisionID          string `json:"decision_id"`
	ProjectID           string `json:"project_id"`
	RecordID            string `json:"record_id"`
	ItemID              string `json:"item_id"`
	Runner              string `json:"runner"`
	WorkRevision        int    `json:"work_revision"`
	AttemptID           string `json:"attempt_id"`
	ParentAttemptID     string `json:"parent_attempt_id"`
	SessionRef          string `json:"session_ref"`
	ParentSessionRef    string `json:"parent_session_ref"`
	TargetAttemptID     string `json:"target_attempt_id"`
	TargetSessionRef    string `json:"target_session_ref"`
	Kind                string `json:"kind"`
	Reason              string `json:"reason"`
	BranchName          string `json:"branch_name"`
	WorkspacePath       string `json:"workspace_path"`
	ValidationDelta     string `json:"validation_delta"`
	MergeRule           string `json:"merge_rule"`
	LeaseState          string `json:"lease_state"`
	ContextSignal       string `json:"context_signal"`
	InputTokens         int    `json:"input_tokens"`
	OutputTokens        int    `json:"output_tokens"`
	TotalTokens         int    `json:"total_tokens"`
	ContextWindowTokens int    `json:"context_window_tokens"`
	CreatedAt           string `json:"created_at"`
}

type SupervisorDecision = RuntimeSupervisorDecision

type ExternalLoopEvent struct {
	EventID        string `json:"event_id"`
	ProjectID      string `json:"project_id"`
	RecordID       string `json:"record_id"`
	ItemID         string `json:"item_id"`
	Runner         string `json:"runner"`
	JobID          string `json:"job_id"`
	AttemptID      string `json:"attempt_id"`
	Stage          string `json:"stage"`
	Action         string `json:"action"`
	Status         string `json:"status"`
	Reason         string `json:"reason"`
	PayloadJSON    string `json:"payload_json,omitempty"`
	IdempotencyKey string `json:"idempotency_key"`
	CreatedAt      string `json:"created_at"`
}

type ExternalLoopCaps struct {
	MaxCycles              int `json:"max_cycles"`
	MaxRepairContinuations int `json:"max_repair_continuations"`
	MaxExternalThreads     int `json:"max_external_threads"`
	WallClockTimeoutHours  int `json:"wall_clock_timeout_hours"`
}

type ExternalLoopCounters struct {
	Events              int      `json:"events"`
	Cycles              int      `json:"cycles"`
	RepairContinuations int      `json:"repair_continuations"`
	ExternalThreads     int      `json:"external_threads"`
	DistinctJobIDs      []string `json:"distinct_job_ids"`
}

type RunnerSession struct {
	ProjectID      string `json:"project_id"`
	RecordID       string `json:"record_id"`
	Runner         string `json:"runner"`
	SessionRef     string `json:"session_ref"`
	LastMessageRef string `json:"last_message_ref"`
	WorkspacePath  string `json:"workspace_path"`
	CurrentItemID  string `json:"current_item_id"`
	WorkRevision   int    `json:"work_revision"`
	LastAttemptID  string `json:"last_attempt_id"`
	State          string `json:"state"`
	Resumable      bool   `json:"resumable"`
	StartedAt      string `json:"started_at"`
	LastSeenAt     string `json:"last_seen_at"`
	EndedAt        string `json:"ended_at"`
	LastError      string `json:"last_error"`
}

func OpenRuntimeStore(stateRoot string) (opened *RuntimeStore, openErr error) {
	defer func() {
		if errors.Is(openErr, os.ErrPermission) || errors.Is(openErr, syscall.EPERM) {
			openErr = fmt.Errorf("cannot access Tusker runtime state at %s: %w; run Tusker outside the sandbox, or grant this sandbox access to that existing state directory", stateRoot, openErr)
		}
	}()
	if info, err := os.Lstat(stateRoot); err == nil && info.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("runtime state root is group/world writable: %s", stateRoot)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := ensureRuntimeStateRoot(stateRoot); err != nil {
		return nil, err
	}
	// Inspect and tighten the database path before SQLite opens it. This is
	// deliberately before sql.Open: opening first could follow an attacker-
	// supplied daemon.db symlink.
	if err := tightenRuntimeStateFiles(stateRoot); err != nil {
		return nil, err
	}
	dbPath := runtimeStoreDBPath(stateRoot)
	db, err := sql.Open("sqlite", runtimeStoreSQLiteDSN(dbPath, runtimeStoreBusyTimeout))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	store := &RuntimeStore{db: db, stateRoot: stateRoot}
	if err := store.Migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := tightenRuntimeStateFiles(stateRoot); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := store.ReconcileDuplicateProjects(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := store.EnsureProjectUniqueness(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Resource leases are daemon-wide rather than project-local lock files.
	// Reclaim only leases whose own expiry policy has elapsed; a caller with a
	// stronger liveness probe may keep an expired-but-live holder fenced.
	if _, err := store.ReconcileExpiredResourceLeases(time.Now().UTC(), nil); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Interrupted departure ref intents are reconciled only after the caller
	// supplies the matching registered project. Ref names are project-local;
	// store-only startup must not classify one against an unrelated repository.
	return store, nil
}

const runtimeSchemaVersion = 1

// ensureRuntimeStateRoot establishes a private, non-symlinked state boundary.
// Existing directories are repaired only when owned by this process user;
// an insecure or foreign root is refused rather than followed.
func ensureRuntimeStateRoot(root string) error {
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("runtime state root is empty")
	}
	if info, err := os.Lstat(root); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("runtime state root must be a real directory: %s", root)
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && uint32(os.Getuid()) != stat.Uid {
			return fmt.Errorf("runtime state root is not owned by the current user: %s", root)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return err
		}
	} else {
		return err
	}
	return os.Chmod(root, 0o700)
}

func validateRuntimeStateRoot(root string, readOnly bool) error {
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("runtime state root is empty")
	}
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("runtime state root must be a real directory: %s", root)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		if uint32(os.Getuid()) != stat.Uid {
			return fmt.Errorf("runtime state root is not owned by the current user: %s", root)
		}
	}
	perm := info.Mode().Perm()
	if readOnly && perm&0o077 != 0 {
		return fmt.Errorf("runtime state root is not owner-readable only: %s", root)
	}
	if !readOnly && perm&0o022 != 0 {
		return fmt.Errorf("runtime state root is group/world writable: %s", root)
	}
	return nil
}

func tightenRuntimeStateFiles(root string) error {
	for _, name := range []string{"daemon.db", "daemon.db-wal", "daemon.db-shm"} {
		path := filepath.Join(root, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("runtime database file must be a regular, non-symlink file: %s", path)
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && uint32(os.Getuid()) != stat.Uid {
			return fmt.Errorf("runtime database file is not owned by the current user: %s", path)
		}
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink > 1 {
			return fmt.Errorf("runtime database file has unexpected hard links: %s", path)
		}
		if info.Mode().Perm()&0o022 != 0 {
			return fmt.Errorf("runtime database file is group/world writable: %s", path)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// OpenRuntimeStoreReadOnly opens an existing runtime database without creating
// directories, running migrations, reconciling rows, or taking a write lock.
// Diagnostic commands must use this path so observation cannot change state.
func OpenRuntimeStoreReadOnly(stateRoot string) (*RuntimeStore, error) {
	if err := validateRuntimeStateRoot(stateRoot, true); err != nil {
		return nil, err
	}
	dbPath := runtimeStoreDBPath(stateRoot)
	info, err := os.Lstat(dbPath)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("runtime database file must be a regular, non-symlink file: %s", dbPath)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		if uint32(os.Getuid()) != stat.Uid {
			return nil, fmt.Errorf("runtime database file is not owned by the current user: %s", dbPath)
		}
		if stat.Nlink > 1 {
			return nil, fmt.Errorf("runtime database file has unexpected hard links: %s", dbPath)
		}
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("runtime database file is not owner-readable only: %s", dbPath)
	}
	// SQLite may consume WAL/SHM sidecars even for a read-only connection.
	// Refuse redirected or shared sidecars before handing the path to SQLite;
	// diagnostics must not follow an attacker-controlled companion file.
	for _, name := range []string{"daemon.db-wal", "daemon.db-shm"} {
		path := filepath.Join(stateRoot, name)
		sidecar, statErr := os.Lstat(path)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return nil, statErr
		}
		if sidecar.Mode()&os.ModeSymlink != 0 || !sidecar.Mode().IsRegular() {
			return nil, fmt.Errorf("runtime database sidecar must be a regular, non-symlink file: %s", path)
		}
		st, ok := sidecar.Sys().(*syscall.Stat_t)
		if ok && st.Nlink == 0 {
			// SQLite unlinks a WAL/SHM sidecar during normal checkpoint cleanup.
			// Validate any replacement at the path; an already-unlinked inode
			// cannot be followed by the subsequent read-only open.
			sidecar, statErr = os.Lstat(path)
			if errors.Is(statErr, os.ErrNotExist) {
				continue
			}
			if statErr != nil {
				return nil, statErr
			}
			st, ok = sidecar.Sys().(*syscall.Stat_t)
		}
		if sidecar.Mode()&os.ModeSymlink != 0 || !sidecar.Mode().IsRegular() {
			return nil, fmt.Errorf("runtime database sidecar must be a regular, non-symlink file: %s", path)
		}
		if !ok || st.Uid != uint32(os.Getuid()) || st.Nlink != 1 {
			return nil, fmt.Errorf("runtime database sidecar is not owned by the current user with one link: %s", path)
		}
		if sidecar.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("runtime database sidecar is not owner-readable only: %s", path)
		}
	}
	u := url.URL{Scheme: "file", Path: dbPath}
	q := u.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", int(runtimeStoreBusyTimeout/time.Millisecond)))
	q.Add("_pragma", "query_only(1)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &RuntimeStore{db: db, stateRoot: stateRoot}, nil
}

var (
	runtimeStoreBusyTimeout      = 1500 * time.Millisecond
	runtimeStoreBusyRetryLimit   = 5 * time.Second
	runtimeStoreBusyRetryBackoff = []time.Duration{10 * time.Millisecond, 25 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond}
)

const (
	defaultRunHeartbeatInterval = 15 * time.Second
	defaultRunLeaseTTL          = 60 * time.Second
	defaultReconcileTick        = 5 * time.Minute
)

func runtimeStoreDBPath(stateRoot string) string {
	return filepath.Join(stateRoot, "daemon.db")
}

func runtimeStoreSQLiteDSN(dbPath string, busyTimeout time.Duration) string {
	if abs, err := filepath.Abs(dbPath); err == nil {
		dbPath = abs
	}
	u := url.URL{Scheme: "file", Path: dbPath}
	q := u.Query()
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", int(busyTimeout/time.Millisecond)))
	if durableSyncDisabled {
		q.Add("_pragma", "synchronous(OFF)")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func runtimeLeaseHost() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		return "localhost"
	}
	return host
}

func (s *RuntimeStore) exec(query string, args ...any) (sql.Result, error) {
	var result sql.Result
	err := s.withBusyRetry(func() error {
		var err error
		result, err = s.db.Exec(query, args...)
		return err
	})
	return result, err
}

func (s *RuntimeStore) query(query string, args ...any) (*sql.Rows, error) {
	var rows *sql.Rows
	err := s.withBusyRetry(func() error {
		var err error
		rows, err = s.db.Query(query, args...)
		return err
	})
	return rows, err
}

func (s *RuntimeStore) queryRowScan(query string, args []any, dest ...any) error {
	return s.withBusyRetry(func() error {
		return s.db.QueryRow(query, args...).Scan(dest...)
	})
}

func (s *RuntimeStore) withBusyRetry(op func() error) error {
	deadline := time.Now().Add(runtimeStoreBusyRetryLimit)
	var lastErr error
	for attempt := 0; ; attempt++ {
		err := op()
		if !isRuntimeStoreBusy(err) {
			return err
		}
		lastErr = err
		if runtimeStoreBusyRetryLimit <= 0 || !time.Now().Before(deadline) {
			return lastErr
		}
		backoff := runtimeStoreBusyRetryDelay(attempt)
		if remaining := time.Until(deadline); remaining <= 0 {
			return lastErr
		} else if backoff > remaining {
			backoff = remaining
		}
		time.Sleep(backoff)
	}
}

func runtimeStoreBusyRetryDelay(attempt int) time.Duration {
	if len(runtimeStoreBusyRetryBackoff) == 0 {
		return 10 * time.Millisecond
	}
	if attempt < len(runtimeStoreBusyRetryBackoff) {
		return runtimeStoreBusyRetryBackoff[attempt]
	}
	return runtimeStoreBusyRetryBackoff[len(runtimeStoreBusyRetryBackoff)-1]
}

func isRuntimeStoreBusy(err error) bool {
	if err == nil {
		return false
	}
	var sqliteErr *moderncsqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() & 0xff {
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
			return true
		}
	}
	text := err.Error()
	return strings.Contains(text, "SQLITE_BUSY") || strings.Contains(text, "database is locked")
}

func (s *RuntimeStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *RuntimeStore) Migrate() error {
	// Keep SQLite integrity features enabled on the sole runtime connection;
	// execution-ledger triggers are the compatibility-safe boundary for older
	// tables that predate foreign-key declarations.
	if _, err := s.exec(`PRAGMA foreign_keys = ON;`); err != nil {
		return err
	}
	var version int
	if err := s.queryRowScan(`PRAGMA user_version`, nil, &version); err != nil {
		return err
	}
	if version >= runtimeSchemaVersion && s.runtimeSchemaComplete() {
		return s.migrateWorkerCoordination()
	}
	statements := []string{
		`PRAGMA journal_mode = WAL;`,
		`CREATE TABLE IF NOT EXISTS projects (
			project_id TEXT PRIMARY KEY,
			project_key TEXT NOT NULL,
			repository_key TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL,
			repo_root TEXT NOT NULL,
			vault_root TEXT NOT NULL,
			workflow_path TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			visible INTEGER NOT NULL DEFAULT 1,
			health TEXT NOT NULL DEFAULT 'healthy',
			last_poll_at TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS project_rebind_audit (
			event_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			before_json TEXT NOT NULL,
			after_json TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS project_automation_audit (
			event_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			actor TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT '',
			before_enabled INTEGER NOT NULL,
			after_enabled INTEGER NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS runs (
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			item_id TEXT NOT NULL DEFAULT '',
			runner TEXT NOT NULL DEFAULT '',
			runner_profile TEXT NOT NULL DEFAULT '',
			runner_harness TEXT NOT NULL DEFAULT '',
			runner_model TEXT NOT NULL DEFAULT '',
			runner_effort TEXT NOT NULL DEFAULT '',
			runner_fallback_reason TEXT NOT NULL DEFAULT '',
			worker_policy_fingerprint TEXT NOT NULL DEFAULT '',
			execute_policy_fingerprint TEXT NOT NULL DEFAULT '',
			lane TEXT NOT NULL DEFAULT '',
			lease_state TEXT NOT NULL DEFAULT 'unclaimed',
			lease_owner TEXT NOT NULL DEFAULT '',
			lease_generation INTEGER NOT NULL DEFAULT 0,
			lease_expires_at TEXT NOT NULL DEFAULT '',
			lease_host TEXT NOT NULL DEFAULT '',
			attempt_outcome TEXT NOT NULL DEFAULT 'none',
			active_attempt_id TEXT NOT NULL DEFAULT '',
			workspace_path TEXT NOT NULL DEFAULT '',
			session_ref TEXT NOT NULL DEFAULT '',
			parent_attempt_id TEXT NOT NULL DEFAULT '',
			child_type TEXT NOT NULL DEFAULT '',
			branch_name TEXT NOT NULL DEFAULT '',
			merge_rule TEXT NOT NULL DEFAULT '',
			fanout_group TEXT NOT NULL DEFAULT '',
			cloud_task_id TEXT NOT NULL DEFAULT '',
			cloud_status TEXT NOT NULL DEFAULT '',
			cloud_environment_id TEXT NOT NULL DEFAULT '',
			cloud_attempt_number INTEGER NOT NULL DEFAULT 0,
			pull_request_url TEXT NOT NULL DEFAULT '',
			apply_ref TEXT NOT NULL DEFAULT '',
			logs_summary TEXT NOT NULL DEFAULT '',
			final_summary TEXT NOT NULL DEFAULT '',
			process_pid INTEGER NOT NULL DEFAULT 0,
			process_pgid INTEGER NOT NULL DEFAULT 0,
			process_started_at TEXT NOT NULL DEFAULT '',
			prompt_path TEXT NOT NULL DEFAULT '',
			event_sink_path TEXT NOT NULL DEFAULT '',
			raw_log_path TEXT NOT NULL DEFAULT '',
			status_path TEXT NOT NULL DEFAULT '',
			work_revision INTEGER NOT NULL DEFAULT 0,
			attempt_count INTEGER NOT NULL DEFAULT 0,
			next_retry_at TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			reason_code TEXT NOT NULL DEFAULT '',
			infrastructure_json TEXT NOT NULL DEFAULT '',
			last_event_at TEXT NOT NULL DEFAULT '',
			first_event_at TEXT NOT NULL DEFAULT '',
			last_heartbeat_at TEXT NOT NULL DEFAULT '',
			terminal INTEGER NOT NULL DEFAULT 0,
			started_at TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(project_id, record_id)
		);`,
		`CREATE INDEX IF NOT EXISTS runs_attempt ON runs(project_id, active_attempt_id, lease_generation);`,
		`CREATE INDEX IF NOT EXISTS runs_poll_project ON runs(project_id, updated_at DESC, item_id);`,
		`CREATE INDEX IF NOT EXISTS runs_reconcile ON runs(project_id, updated_at DESC, item_id)
			WHERE terminal = 0 OR lease_state = 'live';`,
		`CREATE TABLE IF NOT EXISTS run_authorizations (
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			lease_generation INTEGER NOT NULL,
			attempt_id TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL,
			actor TEXT NOT NULL,
			trigger TEXT NOT NULL DEFAULT '',
			project_automation_enabled INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			PRIMARY KEY(project_id, record_id, lease_generation)
		);`,
		`CREATE TABLE IF NOT EXISTS run_directives (
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			actor TEXT NOT NULL,
			created_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			state TEXT NOT NULL DEFAULT 'queued',
			reason TEXT NOT NULL DEFAULT '',
			wave_id TEXT NOT NULL DEFAULT '',
			authorization_fingerprint TEXT NOT NULL DEFAULT '',
			wave_authorized_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(project_id, record_id)
		);`,
		`CREATE TABLE IF NOT EXISTS run_identity_metadata (
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			repo_root TEXT NOT NULL,
			workspace_path TEXT NOT NULL,
			workspace_mode TEXT NOT NULL,
			runner TEXT NOT NULL,
			branch TEXT NOT NULL DEFAULT '',
			head TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			PRIMARY KEY(project_id, record_id)
		);`,
		`CREATE TABLE IF NOT EXISTS attempts (
			attempt_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			item_id TEXT NOT NULL DEFAULT '',
			runner TEXT NOT NULL DEFAULT '',
			lane TEXT NOT NULL DEFAULT '',
			worker_policy_fingerprint TEXT NOT NULL DEFAULT '',
			work_revision INTEGER NOT NULL DEFAULT 0,
			workspace_path TEXT NOT NULL DEFAULT '',
			session_ref TEXT NOT NULL DEFAULT '',
			cloud_task_id TEXT NOT NULL DEFAULT '',
			provider_idempotency_key TEXT NOT NULL DEFAULT '',
			cloud_status TEXT NOT NULL DEFAULT '',
			cloud_environment_id TEXT NOT NULL DEFAULT '',
			cloud_attempt_number INTEGER NOT NULL DEFAULT 0,
			pull_request_url TEXT NOT NULL DEFAULT '',
			apply_ref TEXT NOT NULL DEFAULT '',
			logs_summary TEXT NOT NULL DEFAULT '',
			final_summary TEXT NOT NULL DEFAULT '',
			end_state_json TEXT NOT NULL DEFAULT '',
			process_pid INTEGER NOT NULL DEFAULT 0,
			outcome TEXT NOT NULL DEFAULT 'none',
			exit_code INTEGER NOT NULL DEFAULT 0,
			turns_used INTEGER NOT NULL DEFAULT 0,
			prompt_path TEXT NOT NULL DEFAULT '',
			event_sink_path TEXT NOT NULL DEFAULT '',
			raw_log_path TEXT NOT NULL DEFAULT '',
			status_path TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			reason_code TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL DEFAULT '',
			finished_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS review_results (project_id TEXT NOT NULL, task_id TEXT NOT NULL, work_revision INTEGER NOT NULL, attempt_id TEXT NOT NULL, result_json TEXT NOT NULL, PRIMARY KEY(project_id, task_id, work_revision, attempt_id));`,
		// Completion transactions are intentionally independent of mutable task
		// branches.  The identity is a frozen review handoff plus the exact
		// integration tip from which it was staged; replay resumes this row.
		`CREATE TABLE IF NOT EXISTS completion_transactions (transaction_id TEXT PRIMARY KEY, project_id TEXT NOT NULL, task_id TEXT NOT NULL, result_revision TEXT NOT NULL, phase TEXT NOT NULL, transaction_json TEXT NOT NULL, updated_at TEXT NOT NULL);`,
		// Completion issuances deliberately preserve only a public verifier and
		// signed context. The private Ed25519 capability stays in the resident
		// daemon process; a worker which can write Git refs cannot mint a close.
		`CREATE TABLE IF NOT EXISTS completion_authority_issuances (
			authority_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			store_identity TEXT NOT NULL,
			repo_identity TEXT NOT NULL,
			transaction_id TEXT NOT NULL,
			context_json TEXT NOT NULL,
			public_key BLOB NOT NULL,
			issued_at TEXT NOT NULL,
			bound_at TEXT NOT NULL DEFAULT '',
			consumed_at TEXT NOT NULL DEFAULT '',
			revoked_at TEXT NOT NULL DEFAULT '',
			UNIQUE(project_id, transaction_id)
		);`,
		`CREATE TABLE IF NOT EXISTS turns (
			attempt_id TEXT NOT NULL,
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			turn_id TEXT NOT NULL,
			turn_index INTEGER NOT NULL DEFAULT 0,
			session_ref TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
 input_tokens_source TEXT NOT NULL DEFAULT '',
 output_tokens_source TEXT NOT NULL DEFAULT '',
 total_tokens_source TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL DEFAULT '',
			completed_at TEXT NOT NULL DEFAULT '',
			last_event_at TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(attempt_id, turn_id)
		);`,
		`CREATE TABLE IF NOT EXISTS supervisor_decisions (
			decision_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			item_id TEXT NOT NULL DEFAULT '',
			runner TEXT NOT NULL DEFAULT '',
			work_revision INTEGER NOT NULL DEFAULT 0,
			attempt_id TEXT NOT NULL DEFAULT '',
			parent_attempt_id TEXT NOT NULL DEFAULT '',
			session_ref TEXT NOT NULL DEFAULT '',
			parent_session_ref TEXT NOT NULL DEFAULT '',
			target_attempt_id TEXT NOT NULL DEFAULT '',
			target_session_ref TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			reason TEXT NOT NULL DEFAULT '',
			branch_name TEXT NOT NULL DEFAULT '',
			workspace_path TEXT NOT NULL DEFAULT '',
			validation_delta TEXT NOT NULL DEFAULT '',
			merge_rule TEXT NOT NULL DEFAULT '',
			lease_state TEXT NOT NULL DEFAULT '',
			context_signal TEXT NOT NULL DEFAULT '',
			input_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
			context_window_tokens INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS sessions (
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			runner TEXT NOT NULL,
			session_ref TEXT NOT NULL,
			last_message_ref TEXT NOT NULL DEFAULT '',
			workspace_path TEXT NOT NULL DEFAULT '',
			current_item_id TEXT NOT NULL DEFAULT '',
			work_revision INTEGER NOT NULL DEFAULT 0,
			last_attempt_id TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL DEFAULT 'open',
			resumable INTEGER NOT NULL DEFAULT 1,
			started_at TEXT NOT NULL DEFAULT '',
			last_seen_at TEXT NOT NULL DEFAULT '',
			ended_at TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(project_id, session_ref)
		);`,
		`CREATE INDEX IF NOT EXISTS sessions_latest ON sessions(project_id, record_id, runner, last_seen_at DESC, started_at DESC);`,
		`CREATE TABLE IF NOT EXISTS apply_inputs (
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			item_id TEXT NOT NULL DEFAULT '',
			runner TEXT NOT NULL DEFAULT '',
			job_id TEXT NOT NULL DEFAULT '',
			attempt_id TEXT NOT NULL DEFAULT '',
			event_id TEXT NOT NULL DEFAULT '',
			work_revision INTEGER NOT NULL DEFAULT 0,
			path TEXT NOT NULL,
			rel_path TEXT NOT NULL DEFAULT '',
			sha256 TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL DEFAULT 'patch',
			created_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(project_id, record_id, sha256, path)
		);`,
		`CREATE TABLE IF NOT EXISTS daemon_settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS agent_contacts (
			project_id TEXT NOT NULL, task_id TEXT NOT NULL, role TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '', address_kind TEXT NOT NULL,
			address_id TEXT NOT NULL, generation INTEGER NOT NULL DEFAULT 1,
			predecessor_id TEXT NOT NULL DEFAULT '', endpoint_json TEXT NOT NULL DEFAULT '{}',
			updated_at TEXT NOT NULL, PRIMARY KEY(project_id, task_id, role, name)
		);`,
		`CREATE TABLE IF NOT EXISTS agent_messages (
			id TEXT PRIMARY KEY, idempotency_key TEXT NOT NULL, project_id TEXT NOT NULL,
			sender TEXT NOT NULL, recipient_kind TEXT NOT NULL, recipient_id TEXT NOT NULL,
			origin_task_id TEXT NOT NULL DEFAULT '', origin_wave_id TEXT NOT NULL DEFAULT '',
			work_revision INTEGER NOT NULL DEFAULT 0, route_generation INTEGER NOT NULL DEFAULT 0,
			recipient_generation INTEGER NOT NULL DEFAULT 0,
			kind TEXT NOT NULL, body TEXT NOT NULL, reply_to TEXT NOT NULL DEFAULT '',
			reply_required INTEGER NOT NULL DEFAULT 0, yield_sender INTEGER NOT NULL DEFAULT 0,
			state TEXT NOT NULL DEFAULT 'queued', transport_state TEXT NOT NULL DEFAULT 'pending',
			consumed_at TEXT NOT NULL DEFAULT '', answered_at TEXT NOT NULL DEFAULT '',
			applied_at TEXT NOT NULL DEFAULT '', expires_at TEXT NOT NULL DEFAULT '', awaiting_until TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL,
			UNIQUE(project_id, sender, idempotency_key)
		);`,
		`CREATE INDEX IF NOT EXISTS agent_messages_recipient ON agent_messages(project_id, recipient_kind, recipient_id, state, created_at);`,
		`CREATE INDEX IF NOT EXISTS agent_messages_open_questions ON agent_messages(project_id, created_at, id)
			WHERE kind = 'question' AND answered_at = '';`,
		`CREATE TABLE IF NOT EXISTS agent_wakeups (
			id TEXT PRIMARY KEY, project_id TEXT NOT NULL, recipient_kind TEXT NOT NULL,
			recipient_id TEXT NOT NULL, reason TEXT NOT NULL, message_ids_json TEXT NOT NULL DEFAULT '[]',
			state TEXT NOT NULL DEFAULT 'queued', model_turns INTEGER NOT NULL DEFAULT 0,
			claim_id TEXT NOT NULL DEFAULT '', claimed_at TEXT NOT NULL DEFAULT '',
			idempotency_key TEXT NOT NULL, created_at TEXT NOT NULL,
			UNIQUE(project_id,idempotency_key)
		);`,
		`CREATE INDEX IF NOT EXISTS agent_wakeups_pending ON agent_wakeups(state, claimed_at, project_id);`,
		`CREATE TABLE IF NOT EXISTS architect_continuations (
			id TEXT PRIMARY KEY, project_id TEXT NOT NULL, objective_id TEXT NOT NULL,
			trigger_key TEXT NOT NULL, report_json TEXT NOT NULL, proposal_json TEXT NOT NULL DEFAULT '{}',
			state TEXT NOT NULL DEFAULT 'pending', applied_wave_id TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL,
			UNIQUE(project_id,objective_id,trigger_key)
		);`,
		`CREATE TABLE IF NOT EXISTS gate_ledger (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			tree_hash TEXT NOT NULL,
			command TEXT NOT NULL,
			profile TEXT NOT NULL DEFAULT '',
			toolchain TEXT NOT NULL DEFAULT '',
			host TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			passed_at TEXT NOT NULL,
			provider_receipt_json TEXT NOT NULL DEFAULT '',
			UNIQUE(project_id, tree_hash, command, profile, toolchain)
		);`,
		`CREATE TABLE IF NOT EXISTS batch_gate_runs (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			tree_hash TEXT NOT NULL DEFAULT '',
			profile TEXT NOT NULL DEFAULT '',
			commands_json TEXT NOT NULL DEFAULT '[]',
			status TEXT NOT NULL,
			started_at TEXT NOT NULL,
			finished_at TEXT NOT NULL DEFAULT '',
			first_failure TEXT NOT NULL DEFAULT ''
		);`,
		// resource_leases is intentionally global: resource_name is the primary
		// key, so two registered projects contend through this one daemon DB.
		// Rows are retained after release for generation fencing and recovery
		// audit; resource_lease_events records every attributable takeover.
		`CREATE TABLE IF NOT EXISTS resource_leases (
			resource_name TEXT PRIMARY KEY,
			owner TEXT NOT NULL DEFAULT '',
			purpose TEXT NOT NULL DEFAULT '',
			project_id TEXT NOT NULL DEFAULT '',
			departure_id TEXT NOT NULL DEFAULT '',
			heartbeat_at TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL DEFAULT '',
			generation INTEGER NOT NULL DEFAULT 0,
			state TEXT NOT NULL DEFAULT 'released',
			released_at TEXT NOT NULL DEFAULT '',
			release_reason TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE TABLE IF NOT EXISTS resource_lease_events (
			event_id TEXT PRIMARY KEY,
			resource_name TEXT NOT NULL,
			event_type TEXT NOT NULL,
			owner TEXT NOT NULL DEFAULT '',
			generation INTEGER NOT NULL DEFAULT 0,
			previous_owner TEXT NOT NULL DEFAULT '',
			previous_generation INTEGER NOT NULL DEFAULT 0,
			reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS resource_lease_events_resource
			ON resource_lease_events(resource_name, created_at);`,
		// departure_runs deliberately keeps structured operational facts in JSON
		// columns rather than copying raw command output into the runtime DB. A
		// departure is system work, not a task attempt: its natural idempotency key
		// is the policy window, not a task record id.
		`CREATE TABLE IF NOT EXISTS departure_runs (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			policy_id TEXT NOT NULL,
			scheduled_window TEXT NOT NULL,
			state TEXT NOT NULL,
			state_revision INTEGER NOT NULL DEFAULT 1,
			candidate_json TEXT NOT NULL DEFAULT '{}',
			gate_json TEXT NOT NULL DEFAULT '{}',
			promotion_json TEXT NOT NULL DEFAULT '{}',
			release_json TEXT NOT NULL DEFAULT '{}',
			skip_reason TEXT NOT NULL DEFAULT '',
			block_reason TEXT NOT NULL DEFAULT '',
			execution_last_error TEXT NOT NULL DEFAULT '',
			execution_last_error_at TEXT NOT NULL DEFAULT '',
			execution_error_count INTEGER NOT NULL DEFAULT 0,
			model_invocation_count INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(project_id, policy_id, scheduled_window)
		);`,
		// Landing authority issuances deliberately retain public verification
		// material only. The matching private capability exists solely in the
		// resident daemon's memory and is never serialised, inherited, or exposed
		// through a CLI/API. A gate child therefore cannot mint a valid receipt by
		// editing the cache or this database.
		`CREATE TABLE IF NOT EXISTS landing_authority_issuances (
			authority_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			repo_identity TEXT NOT NULL,
			departure_id TEXT NOT NULL,
			policy_id TEXT NOT NULL,
			scheduled_window TEXT NOT NULL,
			session_id TEXT NOT NULL,
			host_identity TEXT NOT NULL,
			process_identity TEXT NOT NULL,
			generation INTEGER NOT NULL,
			context_json TEXT NOT NULL,
			public_key BLOB NOT NULL,
			issued_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			revoked_at TEXT NOT NULL DEFAULT '',
			consumed_at TEXT NOT NULL DEFAULT '',
			UNIQUE(project_id, departure_id, generation)
		);`,
		`CREATE TABLE IF NOT EXISTS agent_access_approvals (
			request_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			task_id TEXT NOT NULL DEFAULT '',
			attempt_id TEXT NOT NULL,
			execution_id TEXT NOT NULL DEFAULT '',
			session_id TEXT NOT NULL,
			native_request_id TEXT NOT NULL,
			route TEXT NOT NULL,
			policy_fingerprint TEXT NOT NULL,
			tool TEXT NOT NULL,
			binding_digest TEXT NOT NULL,
			args_digest TEXT NOT NULL,
			redacted_arguments_json TEXT NOT NULL DEFAULT '{}',
			working_directory TEXT NOT NULL DEFAULT '',
			targets_json TEXT NOT NULL DEFAULT '[]',
			reason TEXT NOT NULL DEFAULT '',
			native_option_id TEXT NOT NULL,
			native_option_kind TEXT NOT NULL DEFAULT 'allow_once',
			state TEXT NOT NULL DEFAULT 'pending',
			state_revision INTEGER NOT NULL DEFAULT 1,
			expires_at TEXT NOT NULL,
			live_until TEXT NOT NULL DEFAULT '',
			decision TEXT NOT NULL DEFAULT '',
			decision_actor TEXT NOT NULL DEFAULT '',
			decision_at TEXT NOT NULL DEFAULT '',
			terminal_reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(attempt_id, native_request_id)
		);`,
		`CREATE INDEX IF NOT EXISTS agent_access_approvals_lookup
			ON agent_access_approvals(project_id, task_id, state, created_at);`,
		`CREATE TABLE IF NOT EXISTS external_loop_events (
			event_id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			record_id TEXT NOT NULL,
			item_id TEXT NOT NULL DEFAULT '',
			runner TEXT NOT NULL DEFAULT '',
			job_id TEXT NOT NULL DEFAULT '',
			attempt_id TEXT NOT NULL DEFAULT '',
			stage TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			payload_json TEXT NOT NULL DEFAULT '',
			idempotency_key TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS external_loop_events_idempotency
			ON external_loop_events(project_id, record_id, idempotency_key);`,
		`CREATE TABLE IF NOT EXISTS process_inventory (
			id INTEGER PRIMARY KEY,
			owner TEXT NOT NULL,
			kind TEXT NOT NULL,
			pid INTEGER NOT NULL,
			pgid INTEGER NOT NULL,
			process_start TEXT NOT NULL DEFAULT '',
			starter TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL,
			last_sign_of_life TEXT NOT NULL DEFAULT '',
			ended_at TEXT NOT NULL DEFAULT '',
			end_reason TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS process_inventory_open
			ON process_inventory(ended_at, starter);`,
		`CREATE TABLE IF NOT EXISTS process_events (
			id INTEGER PRIMARY KEY,
			process_id INTEGER NOT NULL,
			owner TEXT NOT NULL,
			pid INTEGER NOT NULL,
			pgid INTEGER NOT NULL,
			kind TEXT NOT NULL,
			reason TEXT NOT NULL,
			rule TEXT NOT NULL,
			at TEXT NOT NULL
		);`,
	}
	for _, stmt := range statements {
		if _, err := s.exec(stmt); err != nil {
			return err
		}
	}
	if err := s.migrateExternalApplyScopes(); err != nil {
		return err
	}
	if err := s.ensureColumn("projects", "visible", `ALTER TABLE projects ADD COLUMN visible INTEGER NOT NULL DEFAULT 1`); err != nil {
		return err
	}
	if err := s.ensureColumn("projects", "repository_key", `ALTER TABLE projects ADD COLUMN repository_key TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"event_id", `ALTER TABLE apply_inputs ADD COLUMN event_id TEXT NOT NULL DEFAULT ''`},
		{"work_revision", `ALTER TABLE apply_inputs ADD COLUMN work_revision INTEGER NOT NULL DEFAULT 0`},
	} {
		if err := s.ensureColumn("apply_inputs", column.name, column.stmt); err != nil {
			return err
		}
	}
	if _, err := s.exec(`CREATE INDEX IF NOT EXISTS apply_inputs_scope
		ON apply_inputs(project_id, record_id, work_revision, event_id, job_id, created_at)`); err != nil {
		return err
	}
	if err := s.backfillProjectRepositoryKeys(); err != nil {
		return err
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"execution_last_error", `ALTER TABLE departure_runs ADD COLUMN execution_last_error TEXT NOT NULL DEFAULT ''`},
		{"execution_last_error_at", `ALTER TABLE departure_runs ADD COLUMN execution_last_error_at TEXT NOT NULL DEFAULT ''`},
		{"execution_error_count", `ALTER TABLE departure_runs ADD COLUMN execution_error_count INTEGER NOT NULL DEFAULT 0`},
	} {
		if err := s.ensureColumn("departure_runs", column.name, column.stmt); err != nil {
			return err
		}
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"wave_id", `ALTER TABLE run_directives ADD COLUMN wave_id TEXT NOT NULL DEFAULT ''`},
		{"authorization_fingerprint", `ALTER TABLE run_directives ADD COLUMN authorization_fingerprint TEXT NOT NULL DEFAULT ''`},
		{"wave_authorized_at", `ALTER TABLE run_directives ADD COLUMN wave_authorized_at TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("run_directives", column.name, column.stmt); err != nil {
			return err
		}
	}
	if err := s.migrateGateLedgerToolchain(); err != nil {
		return err
	}
	if err := s.ensureColumn("completion_authority_issuances", "store_identity", `ALTER TABLE completion_authority_issuances ADD COLUMN store_identity TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("gate_ledger", "provider_receipt_json", `ALTER TABLE gate_ledger ADD COLUMN provider_receipt_json TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("run_authorizations", "attempt_id", `ALTER TABLE run_authorizations ADD COLUMN attempt_id TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("attempts", "provider_idempotency_key", `ALTER TABLE attempts ADD COLUMN provider_idempotency_key TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "work_revision", `ALTER TABLE runs ADD COLUMN work_revision INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "lane", `ALTER TABLE runs ADD COLUMN lane TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"runner_profile", `ALTER TABLE runs ADD COLUMN runner_profile TEXT NOT NULL DEFAULT ''`},
		{"runner_harness", `ALTER TABLE runs ADD COLUMN runner_harness TEXT NOT NULL DEFAULT ''`},
		{"runner_model", `ALTER TABLE runs ADD COLUMN runner_model TEXT NOT NULL DEFAULT ''`},
		{"runner_effort", `ALTER TABLE runs ADD COLUMN runner_effort TEXT NOT NULL DEFAULT ''`},
		{"runner_fallback_reason", `ALTER TABLE runs ADD COLUMN runner_fallback_reason TEXT NOT NULL DEFAULT ''`},
		{"worker_policy_fingerprint", `ALTER TABLE runs ADD COLUMN worker_policy_fingerprint TEXT NOT NULL DEFAULT ''`},
		{"execute_policy_fingerprint", `ALTER TABLE runs ADD COLUMN execute_policy_fingerprint TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("runs", column.name, column.stmt); err != nil {
			return err
		}
	}
	if err := s.ensureColumn("runs", "active_attempt_id", `ALTER TABLE runs ADD COLUMN active_attempt_id TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "process_pid", `ALTER TABLE runs ADD COLUMN process_pid INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"cloud_task_id", `ALTER TABLE runs ADD COLUMN cloud_task_id TEXT NOT NULL DEFAULT ''`},
		{"cloud_status", `ALTER TABLE runs ADD COLUMN cloud_status TEXT NOT NULL DEFAULT ''`},
		{"cloud_environment_id", `ALTER TABLE runs ADD COLUMN cloud_environment_id TEXT NOT NULL DEFAULT ''`},
		{"cloud_attempt_number", `ALTER TABLE runs ADD COLUMN cloud_attempt_number INTEGER NOT NULL DEFAULT 0`},
		{"pull_request_url", `ALTER TABLE runs ADD COLUMN pull_request_url TEXT NOT NULL DEFAULT ''`},
		{"apply_ref", `ALTER TABLE runs ADD COLUMN apply_ref TEXT NOT NULL DEFAULT ''`},
		{"logs_summary", `ALTER TABLE runs ADD COLUMN logs_summary TEXT NOT NULL DEFAULT ''`},
		{"final_summary", `ALTER TABLE runs ADD COLUMN final_summary TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("runs", column.name, column.stmt); err != nil {
			return err
		}
	}
	if err := s.ensureColumn("runs", "prompt_path", `ALTER TABLE runs ADD COLUMN prompt_path TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "event_sink_path", `ALTER TABLE runs ADD COLUMN event_sink_path TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "raw_log_path", `ALTER TABLE runs ADD COLUMN raw_log_path TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "status_path", `ALTER TABLE runs ADD COLUMN status_path TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "attempt_count", `ALTER TABLE runs ADD COLUMN attempt_count INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "next_retry_at", `ALTER TABLE runs ADD COLUMN next_retry_at TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "last_error", `ALTER TABLE runs ADD COLUMN last_error TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "reason_code", `ALTER TABLE runs ADD COLUMN reason_code TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("runs", "infrastructure_json", `ALTER TABLE runs ADD COLUMN infrastructure_json TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"lease_owner", `ALTER TABLE runs ADD COLUMN lease_owner TEXT NOT NULL DEFAULT ''`},
		{"lease_generation", `ALTER TABLE runs ADD COLUMN lease_generation INTEGER NOT NULL DEFAULT 0`},
		{"lease_expires_at", `ALTER TABLE runs ADD COLUMN lease_expires_at TEXT NOT NULL DEFAULT ''`},
		{"lease_host", `ALTER TABLE runs ADD COLUMN lease_host TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("runs", column.name, column.stmt); err != nil {
			return err
		}
	}
	if err := s.ensureColumn("runs", "last_event_at", `ALTER TABLE runs ADD COLUMN last_event_at TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"process_pgid", `ALTER TABLE runs ADD COLUMN process_pgid INTEGER NOT NULL DEFAULT 0`},
		{"process_started_at", `ALTER TABLE runs ADD COLUMN process_started_at TEXT NOT NULL DEFAULT ''`},
		{"first_event_at", `ALTER TABLE runs ADD COLUMN first_event_at TEXT NOT NULL DEFAULT ''`},
		{"last_heartbeat_at", `ALTER TABLE runs ADD COLUMN last_heartbeat_at TEXT NOT NULL DEFAULT ''`},
		{"terminal", `ALTER TABLE runs ADD COLUMN terminal INTEGER NOT NULL DEFAULT 0`},
	} {
		if err := s.ensureColumn("runs", column.name, column.stmt); err != nil {
			return err
		}
	}
	// hand_run is deliberately nullable with no default: rows claimed before this
	// column existed scan back as NULL (origin unknown -> render falls back to the
	// task-keyed marker), while every claim under ClaimRunLease stamps an explicit
	// 0/1 that renders authoritatively without touching the filesystem.
	if err := s.ensureColumn("runs", "hand_run", `ALTER TABLE runs ADD COLUMN hand_run INTEGER`); err != nil {
		return err
	}
	if err := s.ensureColumn("attempts", "process_pid", `ALTER TABLE attempts ADD COLUMN process_pid INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := s.ensureColumn("attempts", "lane", `ALTER TABLE attempts ADD COLUMN lane TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("attempts", "status_path", `ALTER TABLE attempts ADD COLUMN status_path TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("attempts", "reason_code", `ALTER TABLE attempts ADD COLUMN reason_code TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("attempts", "turns_used", `ALTER TABLE attempts ADD COLUMN turns_used INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	if err := s.ensureColumn("attempts", "worker_policy_fingerprint", `ALTER TABLE attempts ADD COLUMN worker_policy_fingerprint TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"parent_attempt_id", `ALTER TABLE attempts ADD COLUMN parent_attempt_id TEXT NOT NULL DEFAULT ''`},
		{"child_type", `ALTER TABLE attempts ADD COLUMN child_type TEXT NOT NULL DEFAULT ''`},
		{"branch_name", `ALTER TABLE attempts ADD COLUMN branch_name TEXT NOT NULL DEFAULT ''`},
		{"merge_rule", `ALTER TABLE attempts ADD COLUMN merge_rule TEXT NOT NULL DEFAULT ''`},
		{"fanout_group", `ALTER TABLE attempts ADD COLUMN fanout_group TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("attempts", column.name, column.stmt); err != nil {
			return err
		}
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"cloud_task_id", `ALTER TABLE attempts ADD COLUMN cloud_task_id TEXT NOT NULL DEFAULT ''`},
		{"cloud_status", `ALTER TABLE attempts ADD COLUMN cloud_status TEXT NOT NULL DEFAULT ''`},
		{"cloud_environment_id", `ALTER TABLE attempts ADD COLUMN cloud_environment_id TEXT NOT NULL DEFAULT ''`},
		{"cloud_attempt_number", `ALTER TABLE attempts ADD COLUMN cloud_attempt_number INTEGER NOT NULL DEFAULT 0`},
		{"pull_request_url", `ALTER TABLE attempts ADD COLUMN pull_request_url TEXT NOT NULL DEFAULT ''`},
		{"apply_ref", `ALTER TABLE attempts ADD COLUMN apply_ref TEXT NOT NULL DEFAULT ''`},
		{"logs_summary", `ALTER TABLE attempts ADD COLUMN logs_summary TEXT NOT NULL DEFAULT ''`},
		{"final_summary", `ALTER TABLE attempts ADD COLUMN final_summary TEXT NOT NULL DEFAULT ''`},
		{"end_state_json", `ALTER TABLE attempts ADD COLUMN end_state_json TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("attempts", column.name, column.stmt); err != nil {
			return err
		}
	}
	if err := s.ensureColumn("sessions", "last_message_ref", `ALTER TABLE sessions ADD COLUMN last_message_ref TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	for _, column := range []struct{ name, stmt string }{
		{"claim_id", `ALTER TABLE agent_wakeups ADD COLUMN claim_id TEXT NOT NULL DEFAULT ''`},
		{"claimed_at", `ALTER TABLE agent_wakeups ADD COLUMN claimed_at TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("agent_wakeups", column.name, column.stmt); err != nil {
			return err
		}
	}
	if err := s.ensureColumn("agent_messages", "awaiting_until", `ALTER TABLE agent_messages ADD COLUMN awaiting_until TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if err := s.ensureColumn("agent_messages", "recipient_generation", `ALTER TABLE agent_messages ADD COLUMN recipient_generation INTEGER NOT NULL DEFAULT 0`); err != nil {
		return err
	}
	for _, column := range []struct{ name, stmt string }{
		{"applied_wave_id", `ALTER TABLE architect_continuations ADD COLUMN applied_wave_id TEXT NOT NULL DEFAULT ''`},
		{"last_error", `ALTER TABLE architect_continuations ADD COLUMN last_error TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("architect_continuations", column.name, column.stmt); err != nil {
			return err
		}
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"turn_index", `ALTER TABLE turns ADD COLUMN turn_index INTEGER NOT NULL DEFAULT 0`},
		{"session_ref", `ALTER TABLE turns ADD COLUMN session_ref TEXT NOT NULL DEFAULT ''`},
		{"status", `ALTER TABLE turns ADD COLUMN status TEXT NOT NULL DEFAULT ''`},
		{"input_tokens", `ALTER TABLE turns ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0`},
		{"output_tokens", `ALTER TABLE turns ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0`},
		{"total_tokens", `ALTER TABLE turns ADD COLUMN total_tokens INTEGER NOT NULL DEFAULT 0`},
		{"input_tokens_source", `ALTER TABLE turns ADD COLUMN input_tokens_source TEXT NOT NULL DEFAULT ''`},
		{"output_tokens_source", `ALTER TABLE turns ADD COLUMN output_tokens_source TEXT NOT NULL DEFAULT ''`},
		{"total_tokens_source", `ALTER TABLE turns ADD COLUMN total_tokens_source TEXT NOT NULL DEFAULT ''`},
		{"started_at", `ALTER TABLE turns ADD COLUMN started_at TEXT NOT NULL DEFAULT ''`},
		{"completed_at", `ALTER TABLE turns ADD COLUMN completed_at TEXT NOT NULL DEFAULT ''`},
		{"last_event_at", `ALTER TABLE turns ADD COLUMN last_event_at TEXT NOT NULL DEFAULT ''`},
		{"last_error", `ALTER TABLE turns ADD COLUMN last_error TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("turns", column.name, column.stmt); err != nil {
			return err
		}
	}
	for _, column := range []struct {
		name string
		stmt string
	}{
		{"item_id", `ALTER TABLE supervisor_decisions ADD COLUMN item_id TEXT NOT NULL DEFAULT ''`},
		{"runner", `ALTER TABLE supervisor_decisions ADD COLUMN runner TEXT NOT NULL DEFAULT ''`},
		{"work_revision", `ALTER TABLE supervisor_decisions ADD COLUMN work_revision INTEGER NOT NULL DEFAULT 0`},
		{"attempt_id", `ALTER TABLE supervisor_decisions ADD COLUMN attempt_id TEXT NOT NULL DEFAULT ''`},
		{"parent_attempt_id", `ALTER TABLE supervisor_decisions ADD COLUMN parent_attempt_id TEXT NOT NULL DEFAULT ''`},
		{"session_ref", `ALTER TABLE supervisor_decisions ADD COLUMN session_ref TEXT NOT NULL DEFAULT ''`},
		{"parent_session_ref", `ALTER TABLE supervisor_decisions ADD COLUMN parent_session_ref TEXT NOT NULL DEFAULT ''`},
		{"target_attempt_id", `ALTER TABLE supervisor_decisions ADD COLUMN target_attempt_id TEXT NOT NULL DEFAULT ''`},
		{"target_session_ref", `ALTER TABLE supervisor_decisions ADD COLUMN target_session_ref TEXT NOT NULL DEFAULT ''`},
		{"kind", `ALTER TABLE supervisor_decisions ADD COLUMN kind TEXT NOT NULL DEFAULT ''`},
		{"reason", `ALTER TABLE supervisor_decisions ADD COLUMN reason TEXT NOT NULL DEFAULT ''`},
		{"branch_name", `ALTER TABLE supervisor_decisions ADD COLUMN branch_name TEXT NOT NULL DEFAULT ''`},
		{"workspace_path", `ALTER TABLE supervisor_decisions ADD COLUMN workspace_path TEXT NOT NULL DEFAULT ''`},
		{"validation_delta", `ALTER TABLE supervisor_decisions ADD COLUMN validation_delta TEXT NOT NULL DEFAULT ''`},
		{"merge_rule", `ALTER TABLE supervisor_decisions ADD COLUMN merge_rule TEXT NOT NULL DEFAULT ''`},
		{"lease_state", `ALTER TABLE supervisor_decisions ADD COLUMN lease_state TEXT NOT NULL DEFAULT ''`},
		{"context_signal", `ALTER TABLE supervisor_decisions ADD COLUMN context_signal TEXT NOT NULL DEFAULT ''`},
		{"input_tokens", `ALTER TABLE supervisor_decisions ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0`},
		{"output_tokens", `ALTER TABLE supervisor_decisions ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0`},
		{"total_tokens", `ALTER TABLE supervisor_decisions ADD COLUMN total_tokens INTEGER NOT NULL DEFAULT 0`},
		{"context_window_tokens", `ALTER TABLE supervisor_decisions ADD COLUMN context_window_tokens INTEGER NOT NULL DEFAULT 0`},
		{"created_at", `ALTER TABLE supervisor_decisions ADD COLUMN created_at TEXT NOT NULL DEFAULT ''`},
	} {
		if err := s.ensureColumn("supervisor_decisions", column.name, column.stmt); err != nil {
			return err
		}
	}
	if err := s.migrateExecutionLedger(); err != nil {
		return err
	}
	if err := s.migrateProviderExecutionObservations(); err != nil {
		return err
	}
	if err := s.migrateExecutionTimelines(); err != nil {
		return err
	}
	if err := s.migrateExecutionLifecycle(); err != nil {
		return err
	}
	if err := s.migrateWorkerCoordination(); err != nil {
		return err
	}
	_, err := s.exec(fmt.Sprintf(`PRAGMA user_version = %d`, runtimeSchemaVersion))
	return err
}

// runtimeSchemaComplete is intentionally conservative. user_version is an
// optimization marker, not authority: a copied or hand-edited database with
// a current marker but a missing table/column/index/trigger, or an older
// execution-ledger migration marker, must still take the full migration path.
// The expectation is derived by running the real migration against an
// in-memory database, so it cannot drift from the migration list.
func (s *RuntimeStore) runtimeSchemaComplete() bool {
	want, err := runtimeReferenceSchema()
	if err != nil {
		return false
	}
	have, err := s.schemaFingerprint()
	if err != nil {
		return false
	}
	for key, version := range want {
		if got, ok := have[key]; !ok || got < version {
			return false
		}
	}
	// The ledger migration also repairs same-named index/trigger drift.
	current, err := s.executionLedgerConstraintsCurrent(executionLedgerConstraintVersion, executionLedgerConstraintVersion, executionLedgerConstraintStatements)
	return err == nil && current
}

var (
	runtimeReferenceSchemaOnce sync.Once
	runtimeReferenceSchemaMap  map[string]int
	runtimeReferenceSchemaErr  error
)

// runtimeReferenceSchema migrates a scratch in-memory database once per
// process and records what a fully migrated store contains.
func runtimeReferenceSchema() (map[string]int, error) {
	runtimeReferenceSchemaOnce.Do(func() {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			runtimeReferenceSchemaErr = err
			return
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		ref := &RuntimeStore{db: db}
		if runtimeReferenceSchemaErr = ref.Migrate(); runtimeReferenceSchemaErr == nil {
			runtimeReferenceSchemaMap, runtimeReferenceSchemaErr = ref.schemaFingerprint()
		}
	})
	return runtimeReferenceSchemaMap, runtimeReferenceSchemaErr
}

// schemaFingerprint lists every schema object, every table column, and every
// execution-ledger migration marker (with its version) in one map.
func (s *RuntimeStore) schemaFingerprint() (map[string]int, error) {
	out := map[string]int{}
	rows, err := s.query(`SELECT m.type, m.name, COALESCE(p.name, '') FROM sqlite_master m
		LEFT JOIN pragma_table_info(m.name) p ON m.type = 'table'
		WHERE m.name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var kind, name, column string
		if err := rows.Scan(&kind, &name, &column); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out[kind+":"+name] = 0
		if column != "" {
			out["column:"+name+"."+column] = 0
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if _, ok := out["table:execution_ledger_migrations"]; !ok {
		return out, nil
	}
	rows, err = s.query(`SELECT component, version FROM execution_ledger_migrations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var component string
		var version int
		if err := rows.Scan(&component, &version); err != nil {
			return nil, err
		}
		out["marker:"+component] = version
	}
	return out, rows.Err()
}

// migrateGateLedgerToolchain rebuilds the one early ledger table whose old
// inline UNIQUE constraint omitted toolchain. ALTER TABLE can add the column,
// but cannot replace that autoindex; leaving it would silently overwrite a
// green proof from another compiler/runtime. Legacy rows are retained with an
// empty toolchain and are intentionally not reusable by the new lookup API.
func (s *RuntimeStore) migrateGateLedgerToolchain() error {
	rows, err := s.query(`PRAGMA table_info(gate_ledger)`)
	if err != nil {
		return err
	}
	hasToolchain := false
	for rows.Next() {
		var cid, notNull, pk int
		var name, kind string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		hasToolchain = hasToolchain || name == "toolchain"
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if hasToolchain {
		return nil
	}
	return s.withBusyRetry(func() error {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.Exec(`ALTER TABLE gate_ledger RENAME TO gate_ledger_legacy_toolchain`); err != nil {
			return err
		}
		if _, err := tx.Exec(`CREATE TABLE gate_ledger (
			id TEXT PRIMARY KEY, project_id TEXT NOT NULL, tree_hash TEXT NOT NULL,
			command TEXT NOT NULL, profile TEXT NOT NULL DEFAULT '',
			toolchain TEXT NOT NULL DEFAULT '', host TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0, passed_at TEXT NOT NULL,
			provider_receipt_json TEXT NOT NULL DEFAULT '',
			UNIQUE(project_id, tree_hash, command, profile, toolchain)
		)`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO gate_ledger (id, project_id, tree_hash, command, profile, toolchain, host, duration_ms, passed_at)
			SELECT id, project_id, tree_hash, command, profile, '', host, duration_ms, passed_at FROM gate_ledger_legacy_toolchain`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DROP TABLE gate_ledger_legacy_toolchain`); err != nil {
			return err
		}
		return tx.Commit()
	})
}

// migrateExternalApplyScopes adds a lookup projection without changing the
// immutable event payloads. Backfill and column creation share a transaction,
// so an interrupted migration cannot expose partially projected history.
func (s *RuntimeStore) migrateExternalApplyScopes() error {
	return s.withBusyRetry(func() error {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		needsBackfill := false
		for _, column := range []string{"apply_work_revision", "apply_job_id"} {
			var found int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('external_loop_events') WHERE name = ?`, column).Scan(&found); err != nil {
				return err
			}
			if found == 0 {
				if _, err := tx.Exec(`ALTER TABLE external_loop_events ADD COLUMN ` + column + ` TEXT NOT NULL DEFAULT ''`); err != nil {
					return err
				}
				needsBackfill = true
			}
		}
		if needsBackfill {
			rows, err := tx.Query(`SELECT event_id, stage, action, status, payload_json, job_id FROM external_loop_events`)
			if err != nil {
				return err
			}
			type scope struct{ id, revision, jobID string }
			var scopes []scope
			for rows.Next() {
				var event ExternalLoopEvent
				if err := rows.Scan(&event.EventID, &event.Stage, &event.Action, &event.Status, &event.PayloadJSON, &event.JobID); err != nil {
					_ = rows.Close()
					return err
				}
				revision, jobID := externalApplyScope(event)
				if revision != "" {
					scopes = append(scopes, scope{event.EventID, revision, jobID})
				}
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			if err := rows.Close(); err != nil {
				return err
			}
			for _, scope := range scopes {
				if _, err := tx.Exec(`UPDATE external_loop_events SET apply_work_revision = ?, apply_job_id = ? WHERE event_id = ?`, scope.revision, scope.jobID, scope.id); err != nil {
					return err
				}
			}
		}
		for _, statement := range []string{
			`CREATE INDEX IF NOT EXISTS external_loop_events_apply_revision ON external_loop_events(project_id, record_id, apply_work_revision, created_at DESC, event_id DESC) WHERE apply_work_revision <> ''`,
			`CREATE INDEX IF NOT EXISTS external_loop_events_apply_job ON external_loop_events(project_id, record_id, apply_work_revision, apply_job_id, created_at DESC, event_id DESC) WHERE apply_work_revision <> ''`,
		} {
			if _, err := tx.Exec(statement); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

func (s *RuntimeStore) ensureColumn(tableName, columnName, stmt string) error {
	rows, err := s.query(`PRAGMA table_info(` + tableName + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, kind string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
			return err
		}
		if name == columnName {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Another process opening the same store can add the column between the
	// check and the ALTER; the column existing is the outcome we want.
	if _, err = s.exec(stmt); err != nil && strings.Contains(err.Error(), "duplicate column name") {
		return nil
	}
	return err
}

func (s *RuntimeStore) backfillProjectRepositoryKeys() error {
	rows, err := s.query(`SELECT project_id, repo_root FROM projects WHERE repository_key = ''`)
	if err != nil {
		return err
	}
	type projectRoot struct{ id, root string }
	var projects []projectRoot
	for rows.Next() {
		var project projectRoot
		if err := rows.Scan(&project.id, &project.root); err != nil {
			_ = rows.Close()
			return err
		}
		projects = append(projects, project)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, project := range projects {
		if _, err := s.exec(`UPDATE projects SET repository_key = ? WHERE project_id = ? AND repository_key = ''`, registeredProjectRepositoryKey(project.root), project.id); err != nil {
			return err
		}
	}
	return nil
}

func (s *RuntimeStore) UpsertProject(project RegisteredProject) error {
	if project.Health == "" {
		project.Health = projectHealthHealthy
	}
	if project.RepositoryKey == "" {
		project.RepositoryKey = registeredProjectRepositoryKey(project.RepoRoot)
	}
	_, err := s.exec(`INSERT INTO projects (
		project_id, project_key, repository_key, name, repo_root, vault_root, workflow_path, enabled, health, last_poll_at, last_error
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(project_id) DO UPDATE SET
		project_key=excluded.project_key,
		repository_key=excluded.repository_key,
		name=excluded.name,
		repo_root=excluded.repo_root,
		vault_root=excluded.vault_root,
		workflow_path=excluded.workflow_path,
		enabled=excluded.enabled,
		health=excluded.health,
		last_poll_at=excluded.last_poll_at,
		last_error=excluded.last_error`,
		project.ProjectID, project.ProjectKey, project.RepositoryKey, project.Name, project.RepoRoot, project.VaultRoot, project.WorkflowPath,
		boolToInt(project.Enabled), string(project.Health), project.LastPollAt, project.LastError)
	return err
}

// RegisterProject is the idempotent registration boundary. UpsertProject stays
// available for restoring a known project ID and for fixtures, but user-facing
// registration must not mint a second identity for the same checkout.
func (s *RuntimeStore) RegisterProject(project RegisteredProject) (RegisteredProject, bool, error) {
	project.RepoRoot = canonicalProjectPath(project.RepoRoot)
	project.VaultRoot = canonicalProjectPath(project.VaultRoot)
	project.WorkflowPath = workflowPath(project.VaultRoot)
	projects, err := s.ListProjects()
	if err != nil {
		return RegisteredProject{}, false, err
	}
	for _, existing := range projects {
		// A path alias is the same checkout. A different path in the same Git
		// common directory is a distinct registered checkout and must retain its
		// own project ID, vault, and runtime associations.
		if sameCanonicalProjectPath(existing.RepoRoot, project.RepoRoot) || sameCanonicalProjectPath(existing.VaultRoot, project.VaultRoot) {
			return existing, false, nil
		}
	}
	if err := s.UpsertProject(project); err != nil {
		return RegisteredProject{}, false, err
	}
	return project, true, nil
}

func (s *RuntimeStore) EnsureProjectUniqueness() error {
	if _, err := s.exec(`CREATE UNIQUE INDEX IF NOT EXISTS projects_repo_root_unique ON projects(repo_root)`); err != nil {
		return err
	}
	_, err := s.exec(`CREATE UNIQUE INDEX IF NOT EXISTS projects_vault_root_unique ON projects(vault_root)`)
	return err
}

// ReconcileDuplicateProjects removes duplicate discovery metadata left by old
// registration paths. Runtime rows are deliberately retained under their
// original project IDs: cleanup must never destroy execution history merely to
// tidy the sidebar.
func (s *RuntimeStore) ReconcileDuplicateProjects() ([]string, error) {
	projects, err := s.ListProjects()
	if err != nil {
		return nil, err
	}
	removed := make([]string, 0)
	for i := 0; i < len(projects); i++ {
		keeper := projects[i]
		if keeper.ProjectID == "" {
			continue
		}
		for j := i + 1; j < len(projects); j++ {
			candidate := projects[j]
			if candidate.ProjectID == "" || (!sameCanonicalProjectPath(keeper.RepoRoot, candidate.RepoRoot) && !sameCanonicalProjectPath(keeper.VaultRoot, candidate.VaultRoot)) {
				continue
			}
			if preferRegisteredProject(candidate, keeper) {
				keeper, candidate = candidate, keeper
				projects[i] = keeper
			}
			if err := s.UnregisterProject(candidate.ProjectID); err != nil {
				return removed, err
			}
			removed = append(removed, candidate.ProjectID)
			projects[j].ProjectID = ""
		}
	}
	return removed, nil
}

func preferRegisteredProject(left, right RegisteredProject) bool {
	if left.Enabled != right.Enabled {
		return left.Enabled
	}
	leftHealthy := left.Health == projectHealthHealthy
	rightHealthy := right.Health == projectHealthHealthy
	if leftHealthy != rightHealthy {
		return leftHealthy
	}
	if (left.LastPollAt != "") != (right.LastPollAt != "") {
		return left.LastPollAt != ""
	}
	if left.LastPollAt != right.LastPollAt {
		return left.LastPollAt > right.LastPollAt
	}
	return left.ProjectID < right.ProjectID
}

func sameCanonicalProjectPath(left, right string) bool {
	left = canonicalProjectPath(left)
	right = canonicalProjectPath(right)
	return left != "" && right != "" && left == right
}

func canonicalProjectPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = filepath.Clean(resolved)
	}
	return path
}

func (s *RuntimeStore) RemoveProject(projectID string) error {
	if _, err := s.exec(`DELETE FROM turns WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	if _, err := s.exec(`DELETE FROM external_loop_events WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	if _, err := s.exec(`DELETE FROM supervisor_decisions WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	if _, err := s.exec(`DELETE FROM attempts WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	if _, err := s.exec(`DELETE FROM sessions WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	if _, err := s.exec(`DELETE FROM runs WHERE project_id = ?`, projectID); err != nil {
		return err
	}
	_, err := s.exec(`DELETE FROM projects WHERE project_id = ?`, projectID)
	return err
}

// UnregisterProject removes only daemon discovery metadata. Historical runs,
// attempts, sessions, decisions, and turns remain available for inspection.
// Explicit `projects remove` retains the stronger RemoveProject purge behavior.
func (s *RuntimeStore) UnregisterProject(projectID string) error {
	_, err := s.exec(`DELETE FROM projects WHERE project_id = ?`, projectID)
	return err
}

// ProjectAutomationAuditEvent is one persisted Background-work toggle with
// its exact actor, source, before/after state, and time. Rows written before
// this audit existed keep an empty actor: unaudited historical changes
// remain unattributed rather than guessed.
type ProjectAutomationAuditEvent struct {
	EventID       string `json:"event_id"`
	ProjectID     string `json:"project_id"`
	Actor         string `json:"actor"`
	Source        string `json:"source"`
	BeforeEnabled bool   `json:"before_enabled"`
	AfterEnabled  bool   `json:"after_enabled"`
	CreatedAt     string `json:"created_at"`
}

// SetProjectAutomationAudited flips Background work and persists the exact
// actor/source/before/after/time evidence in the same transaction. A failed
// write rolls everything back and returns an error: it never reports
// success. Idempotent retoggles (before == after) are still recorded so the
// audit distinguishes "requested, already set" from "never requested".
func (s *RuntimeStore) SetProjectAutomationAudited(projectID string, enabled bool, actor, source string) (beforeEnabled bool, err error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return false, tuskerError(errorInvalidArg, "project automation toggle requires project_id")
	}
	err = s.withBusyRetry(func() error {
		tx, txErr := s.db.Begin()
		if txErr != nil {
			return txErr
		}
		defer tx.Rollback()
		var enabledInt int
		if txErr = tx.QueryRow(`SELECT enabled FROM projects WHERE project_id = ?`, projectID).Scan(&enabledInt); txErr != nil {
			if errors.Is(txErr, sql.ErrNoRows) {
				return tuskerError(errorNotFound, "project not found: "+projectID)
			}
			return txErr
		}
		beforeEnabled = enabledInt != 0
		health := projectHealthDisabled
		if enabled {
			health = projectHealthHealthy
		}
		if _, txErr = tx.Exec(`UPDATE projects
			SET enabled = ?, health = ?, last_error = CASE WHEN ? = 1 THEN last_error ELSE '' END
			WHERE project_id = ?`,
			boolToInt(enabled), string(health), boolToInt(enabled), projectID); txErr != nil {
			return txErr
		}
		if _, txErr = tx.Exec(`INSERT INTO project_automation_audit(event_id, project_id, actor, source, before_enabled, after_enabled, created_at) VALUES(?,?,?,?,?,?,?)`,
			"automation-"+strings.ToLower(newRecordID()), projectID,
			strings.TrimSpace(actor), strings.TrimSpace(source),
			boolToInt(beforeEnabled), boolToInt(enabled), time.Now().UTC().Format(time.RFC3339Nano)); txErr != nil {
			return txErr
		}
		if s.projectAutomationAfterUpdate != nil {
			if txErr = s.projectAutomationAfterUpdate(tx); txErr != nil {
				return txErr
			}
		}
		return tx.Commit()
	})
	if err != nil {
		return false, err
	}
	return beforeEnabled, nil
}

// ListProjectAutomationAudit returns the toggle evidence for a project,
// oldest first.
func (s *RuntimeStore) ListProjectAutomationAudit(projectID string) ([]ProjectAutomationAuditEvent, error) {
	rows, err := s.query(`SELECT event_id, project_id, actor, source, before_enabled, after_enabled, created_at FROM project_automation_audit WHERE project_id = ? ORDER BY created_at`, strings.TrimSpace(projectID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []ProjectAutomationAuditEvent
	for rows.Next() {
		var event ProjectAutomationAuditEvent
		var before, after int
		if err := rows.Scan(&event.EventID, &event.ProjectID, &event.Actor, &event.Source, &before, &after, &event.CreatedAt); err != nil {
			return nil, err
		}
		event.BeforeEnabled = before != 0
		event.AfterEnabled = after != 0
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

func (s *RuntimeStore) SetProjectEnabled(projectID string, enabled bool) error {
	health := projectHealthDisabled
	if enabled {
		health = projectHealthHealthy
	}
	result, err := s.exec(`UPDATE projects
		SET enabled = ?, health = ?, last_error = CASE WHEN ? = 1 THEN last_error ELSE '' END
		WHERE project_id = ?`,
		boolToInt(enabled), string(health), boolToInt(enabled), projectID)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return tuskerError(errorNotFound, "project not found: "+projectID)
	}
	return nil
}

// SetProjectHealth records a load failure without rewriting the rest of the
// row, so a stale in-memory project cannot flip enabled back. The write is
// fenced to the vault it loaded from; it reports false if the registration
// has since moved or gone.
func (s *RuntimeStore) SetProjectHealth(projectID, vaultRoot string, health ProjectHealth, lastError string) (bool, error) {
	result, err := s.exec(`UPDATE projects SET health = ?, last_error = ? WHERE project_id = ? AND vault_root = ?`, string(health), lastError, projectID, vaultRoot)
	if err != nil {
		return false, err
	}
	rows, err := result.RowsAffected()
	return rows > 0, err
}

func (s *RuntimeStore) SetProjectVisible(projectID string, visible bool) error {
	result, err := s.exec(`UPDATE projects SET visible = ? WHERE project_id = ?`, boolToInt(visible), projectID)
	if err != nil {
		return err
	}
	if rows, err := result.RowsAffected(); err != nil {
		return err
	} else if rows == 0 {
		return tuskerError(errorNotFound, "project not found: "+projectID)
	}
	return nil
}

// RebindProjectRegistration changes only the location metadata for an existing
// disabled project identity. It deliberately never removes or recreates the
// project row: runtime history is keyed by ProjectID and must survive a move.
// Preconditions that can race with a daemon are checked in this transaction.
func (s *RuntimeStore) RebindProjectRegistration(projectID, repoRoot, vaultRoot string) (before RegisteredProject, after RegisteredProject, changed bool, err error) {
	projectID = strings.TrimSpace(projectID)
	repoRoot = canonicalProjectPath(repoRoot)
	vaultRoot = canonicalProjectPath(vaultRoot)
	if projectID == "" || repoRoot == "" || vaultRoot == "" {
		return before, after, false, tuskerError(errorInvalidArg, "project rebind requires project_id, repo_root, and vault_root")
	}
	err = s.withBusyRetry(func() error {
		tx, txErr := s.db.Begin()
		if txErr != nil {
			return txErr
		}
		defer tx.Rollback()
		before, txErr = registeredProjectByIDTx(tx, projectID)
		if txErr != nil {
			return txErr
		}
		if before.Enabled {
			return tuskerError(errorInvalidTransition, "project must be disabled before rebind: "+projectID)
		}
		if sameCanonicalProjectPath(before.RepoRoot, repoRoot) && sameCanonicalProjectPath(before.VaultRoot, vaultRoot) {
			after = before
			return nil
		}
		if sameCanonicalProjectPath(before.RepoRoot, repoRoot) || sameCanonicalProjectPath(before.VaultRoot, vaultRoot) {
			return tuskerError(errorInvalidArg, "project rebind must change repo_root and vault_root together", withContext(map[string]any{"project_id": projectID, "repo_root": repoRoot, "vault_root": vaultRoot}))
		}
		active, txErr := listProjectNonTerminalRunsTx(tx, projectID)
		if txErr != nil {
			return txErr
		}
		if blocking := projectRebindBlockingRuns(active); len(blocking) != 0 {
			return projectRebindNonTerminalRunsError(projectID, blocking)
		}
		directives, txErr := listActiveRunDirectivesTx(tx, projectID, time.Now().UTC())
		if txErr != nil {
			return txErr
		}
		if len(directives) != 0 {
			return projectRebindActiveDirectivesError(projectID, directives)
		}
		rows, txErr := tx.Query(`SELECT project_id, repo_root, vault_root FROM projects WHERE project_id <> ?`, projectID)
		if txErr != nil {
			return txErr
		}
		defer rows.Close()
		for rows.Next() {
			var otherID, otherRepo, otherVault string
			if txErr = rows.Scan(&otherID, &otherRepo, &otherVault); txErr != nil {
				return txErr
			}
			if sameCanonicalProjectPath(otherRepo, repoRoot) || sameCanonicalProjectPath(otherVault, vaultRoot) {
				return tuskerError(errorInvalidTransition, "project rebind target is already claimed by project "+otherID, withContext(map[string]any{"project_id": projectID, "conflicting_project_id": otherID, "repo_root": repoRoot, "vault_root": vaultRoot}))
			}
		}
		if txErr = rows.Err(); txErr != nil {
			return txErr
		}
		after = before
		after.RepoRoot = repoRoot
		after.VaultRoot = vaultRoot
		after.WorkflowPath = workflowPath(vaultRoot)
		after.Health = projectHealthDisabled
		after.LastError = ""
		after.RepositoryKey = registeredProjectRepositoryKey(after.RepoRoot)
		if _, txErr = tx.Exec(`UPDATE projects SET repo_root = ?, vault_root = ?, workflow_path = ?, repository_key = ?, enabled = ?, health = ?, last_error = ? WHERE project_id = ?`, after.RepoRoot, after.VaultRoot, after.WorkflowPath, after.RepositoryKey, 0, string(after.Health), after.LastError, projectID); txErr != nil {
			return txErr
		}
		beforeJSON, marshalErr := json.Marshal(before)
		if marshalErr != nil {
			return marshalErr
		}
		afterJSON, marshalErr := json.Marshal(after)
		if marshalErr != nil {
			return marshalErr
		}
		if _, txErr = tx.Exec(`INSERT INTO project_rebind_audit(event_id, project_id, before_json, after_json, created_at) VALUES(?,?,?,?,?)`, "rebind-"+strings.ToLower(newRecordID()), projectID, string(beforeJSON), string(afterJSON), time.Now().UTC().Format(time.RFC3339Nano)); txErr != nil {
			return txErr
		}
		if s.rebindProjectAfterUpdate != nil {
			if txErr = s.rebindProjectAfterUpdate(tx); txErr != nil {
				return txErr
			}
		}
		if txErr = tx.Commit(); txErr != nil {
			return txErr
		}
		changed = true
		return nil
	})
	return before, after, changed, err
}

func registeredProjectByIDTx(tx *sql.Tx, projectID string) (RegisteredProject, error) {
	var project RegisteredProject
	var enabled, visible int
	var health string
	err := tx.QueryRow(`SELECT project_id, project_key, repository_key, name, repo_root, vault_root, workflow_path, enabled, visible, health, last_poll_at, last_error FROM projects WHERE project_id = ?`, projectID).Scan(
		&project.ProjectID, &project.ProjectKey, &project.RepositoryKey, &project.Name, &project.RepoRoot, &project.VaultRoot, &project.WorkflowPath, &enabled, &visible, &health, &project.LastPollAt, &project.LastError,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return RegisteredProject{}, tuskerError(errorNotFound, "project not found: "+projectID)
	}
	if err != nil {
		return RegisteredProject{}, err
	}
	project.Enabled = enabled != 0
	project.Visible = visible != 0
	project.Health = ProjectHealth(health)
	return project, nil
}

type ProjectRebindAuditEvent struct {
	ProjectID string            `json:"project_id"`
	Before    RegisteredProject `json:"before"`
	After     RegisteredProject `json:"after"`
	CreatedAt string            `json:"created_at"`
}

func (s *RuntimeStore) ListProjectRebindAudit(projectID string) ([]ProjectRebindAuditEvent, error) {
	rows, err := s.query(`SELECT project_id, before_json, after_json, created_at FROM project_rebind_audit WHERE project_id = ? ORDER BY created_at`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []ProjectRebindAuditEvent
	for rows.Next() {
		var event ProjectRebindAuditEvent
		var beforeJSON, afterJSON string
		if err := rows.Scan(&event.ProjectID, &beforeJSON, &afterJSON, &event.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(beforeJSON), &event.Before); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(afterJSON), &event.After); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func (s *RuntimeStore) CountProjectActiveRuns(projectID string) (int, error) {
	var count int
	err := s.queryRowScan(`SELECT COUNT(*)
		FROM runs
		WHERE project_id = ? AND terminal = 0 AND lease_state IN ('claimed', 'running')`, []any{projectID}, &count)
	return count, err
}

func (s *RuntimeStore) CountProjectNonTerminalRuns(projectID string) (int, error) {
	var count int
	err := s.queryRowScan(`SELECT COUNT(*) FROM runs WHERE project_id = ? AND terminal = 0`, []any{projectID}, &count)
	return count, err
}

func (s *RuntimeStore) ListProjectNonTerminalRuns(projectID string) ([]ProjectNonTerminalRun, error) {
	rows, err := s.query(`SELECT project_id, record_id, item_id, lease_state, active_attempt_id, lane, attempt_outcome,
		lease_owner, workspace_path, session_ref, process_pid, process_pgid
		FROM runs
		WHERE project_id = ? AND terminal = 0
		ORDER BY record_id, item_id, active_attempt_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanProjectNonTerminalRuns(rows)
}

func listProjectNonTerminalRunsTx(tx *sql.Tx, projectID string) ([]ProjectNonTerminalRun, error) {
	rows, err := tx.Query(`SELECT project_id, record_id, item_id, lease_state, active_attempt_id, lane, attempt_outcome,
		lease_owner, workspace_path, session_ref, process_pid, process_pgid
		FROM runs
		WHERE project_id = ? AND terminal = 0
		ORDER BY record_id, item_id, active_attempt_id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanProjectNonTerminalRuns(rows)
}

func scanProjectNonTerminalRuns(rows *sql.Rows) ([]ProjectNonTerminalRun, error) {
	var out []ProjectNonTerminalRun
	for rows.Next() {
		var run ProjectNonTerminalRun
		if err := rows.Scan(&run.ProjectID, &run.RunID, &run.TaskID, &run.Status, &run.AttemptID, &run.Lane, &run.Outcome,
			&run.LeaseOwner, &run.WorkspacePath, &run.SessionRef, &run.ProcessPID, &run.ProcessPGID); err != nil {
			return nil, err
		}
		if strings.TrimSpace(run.TaskID) == "" {
			run.TaskID = run.RunID
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

func projectRebindNonTerminalRunsError(projectID string, runs []ProjectNonTerminalRun) error {
	return tuskerError(
		errorInvalidTransition,
		fmt.Sprintf("project rebind requires zero active runs (non-terminal claimed/running or with active attempts); found %d", len(runs)),
		withHint("inspect each blocking run with `tusker show <run-id> --run --json`; retire only settled legacy runs with `tusker runs retire <run-id> --reason <text> --json`"),
		withContext(map[string]any{
			"project_id":       projectID,
			"active_run_count": len(runs),
			"blocking_runs":    runs,
		}),
	)
}

func (s *RuntimeStore) ListProjects() ([]RegisteredProject, error) {
	rows, err := s.query(`SELECT project_id, project_key, repository_key, name, repo_root, vault_root, workflow_path, enabled, visible, health, last_poll_at, last_error FROM projects ORDER BY name, repo_root`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RegisteredProject
	for rows.Next() {
		var project RegisteredProject
		var enabled, visible int
		var health string
		if err := rows.Scan(&project.ProjectID, &project.ProjectKey, &project.RepositoryKey, &project.Name, &project.RepoRoot, &project.VaultRoot, &project.WorkflowPath, &enabled, &visible, &health, &project.LastPollAt, &project.LastError); err != nil {
			return nil, err
		}
		project.Enabled = enabled != 0
		project.Visible = visible != 0
		project.Health = ProjectHealth(health)
		out = append(out, project)
	}
	return out, rows.Err()
}

func (s *RuntimeStore) ListRuns() ([]RunStatus, error) {
	return s.listRunsQuery(`SELECT ` + runtimeRunColumns + ` FROM runs ORDER BY updated_at DESC, project_id, item_id`)
}

func (s *RuntimeStore) ListRunsForProject(projectID string) ([]RunStatus, error) {
	return s.listRunsQuery(`SELECT `+runtimeRunColumns+` FROM runs WHERE project_id = ? ORDER BY updated_at DESC, project_id, item_id`, projectID)
}

// ListRunsForPoll retains the selected project's history for completion and
// cleanup, plus other projects' active rows for global dispatch capacity.
// An unfiltered full sweep still needs every project's rows.
func (s *RuntimeStore) ListRunsForPoll(projectID string) ([]RunStatus, error) {
	if projectID == "" {
		return s.ListRuns()
	}
	return s.listRunsQuery(`SELECT `+runtimeRunColumns+` FROM runs WHERE project_id = ?
		UNION ALL SELECT `+runtimeRunColumns+` FROM runs WHERE project_id <> ? AND (terminal = 0 OR lease_state = 'live')
		ORDER BY updated_at DESC, project_id, item_id`, projectID, projectID)
}

// ListReconcileRuns excludes completed history while retaining legacy live
// leases, which can still consume capacity even when marked terminal.
func (s *RuntimeStore) ListReconcileRuns(projectID string) ([]RunStatus, error) {
	query := `SELECT ` + runtimeRunColumns + ` FROM runs WHERE (terminal = 0 OR lease_state = 'live')`
	args := []any{}
	if projectID != "" {
		query += ` AND project_id = ?`
		args = append(args, projectID)
	}
	return s.listRunsQuery(query+` ORDER BY updated_at DESC, project_id, item_id`, args...)
}

// LookupRunForAttempt returns the live runtime row for one immutable execution
// attempt. The project, attempt, and lease generation are the full authority
// correlation; no table-wide scan is needed for a graph node.
func (s *RuntimeStore) LookupRunForAttempt(projectID, attemptID string, generation int) (*RunStatus, error) {
	projectID, attemptID = strings.TrimSpace(projectID), strings.TrimSpace(attemptID)
	if projectID == "" || attemptID == "" || generation <= 0 {
		return nil, nil
	}
	rows, err := s.query(`SELECT `+runtimeRunColumns+` FROM runs WHERE project_id = ? AND active_attempt_id = ? AND lease_generation = ? AND lease_state IN (?, ?) ORDER BY updated_at DESC, project_id, item_id LIMIT 1`, projectID, attemptID, generation, string(LeaseStateClaimed), string(LeaseStateRunning))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs, err := scanRunRows(rows, 0)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, nil
	}
	return &runs[0], nil
}

const runtimeRunColumns = `project_id, record_id, item_id, runner, runner_profile, runner_harness, runner_model, runner_effort, runner_fallback_reason, worker_policy_fingerprint, execute_policy_fingerprint, lane, lease_state, lease_owner, lease_generation, lease_expires_at, lease_host, attempt_outcome, active_attempt_id, workspace_path, session_ref, cloud_task_id, cloud_status, cloud_environment_id, cloud_attempt_number, pull_request_url, apply_ref, logs_summary, final_summary, process_pid, process_pgid, process_started_at, prompt_path, event_sink_path, raw_log_path, status_path, work_revision, attempt_count, next_retry_at, last_error, reason_code, infrastructure_json, last_event_at, first_event_at, last_heartbeat_at, terminal, started_at, updated_at, hand_run`

// ListRunsForProjectPage bounds the runtime rows loaded for a Serve snapshot.
// Legacy rows without a project ID are deliberately excluded: once multiple
// projects exist they cannot be attributed safely and must never be projected
// into every project's control plane.
func (s *RuntimeStore) ListRunsForProjectPage(projectID string, limit int) ([]RunStatus, bool, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || limit <= 0 {
		return nil, false, fmt.Errorf("project run page requires project and positive limit")
	}
	rows, err := s.query(`SELECT `+runtimeRunColumns+` FROM runs WHERE project_id = ? ORDER BY updated_at DESC, item_id LIMIT ?`, projectID, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	items, err := scanRunRows(rows, limit)
	if err != nil {
		return nil, false, err
	}
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	return items, truncated, nil
}

func (s *RuntimeStore) listRunsQuery(query string, args ...any) ([]RunStatus, error) {
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRunRows(rows, 0)
}

func scanRunRows(rows *sql.Rows, limit int) ([]RunStatus, error) {
	var out []RunStatus
	for rows.Next() {
		var run RunStatus
		var terminal int
		var handRun sql.NullInt64
		var infrastructureJSON string
		if err := rows.Scan(&run.ProjectID, &run.RecordID, &run.ItemID, &run.Runner, &run.RunnerProfile, &run.RunnerHarness, &run.RunnerModel, &run.RunnerEffort, &run.RunnerFallbackReason, &run.WorkerPolicyFP, &run.ExecutePolicyFP, &run.Lane, &run.LeaseState, &run.LeaseOwner, &run.LeaseGeneration, &run.LeaseExpiresAt, &run.LeaseHost, &run.AttemptOutcome, &run.ActiveAttemptID, &run.WorkspacePath, &run.SessionRef, &run.CloudTaskID, &run.CloudStatus, &run.CloudEnvironmentID, &run.CloudAttemptNumber, &run.PullRequestURL, &run.ApplyRef, &run.LogsSummary, &run.FinalSummary, &run.ProcessPID, &run.ProcessPGID, &run.ProcessStartedAt, &run.PromptPath, &run.EventSinkPath, &run.RawLogPath, &run.StatusPath, &run.WorkRevision, &run.AttemptCount, &run.NextRetryAt, &run.LastError, &run.ReasonCode, &infrastructureJSON, &run.LastEventAt, &run.FirstEventAt, &run.LastHeartbeatAt, &terminal, &run.StartedAt, &run.UpdatedAt, &handRun); err != nil {
			return nil, err
		}
		if strings.TrimSpace(infrastructureJSON) != "" {
			var block RunnerInfrastructureBlock
			if err := json.Unmarshal([]byte(infrastructureJSON), &block); err != nil {
				return nil, fmt.Errorf("decode run infrastructure block: %w", err)
			}
			run.Infrastructure = &block
		}
		run.Terminal = terminal != 0
		run.HandRun = handRun.Valid && handRun.Int64 != 0
		run.HandRunStamped = handRun.Valid
		out = append(out, run)
		if limit > 0 && len(out) >= limit+1 {
			break
		}
	}
	return out, rows.Err()
}

func (s *RuntimeStore) QueueRunDirective(directive RunDirective) (bool, error) {
	if strings.TrimSpace(directive.ProjectID) == "" || strings.TrimSpace(directive.RecordID) == "" || strings.TrimSpace(directive.Actor) == "" {
		return false, tuskerError(errorInvalidArg, "run directive requires project_id, record_id, and actor")
	}
	if strings.TrimSpace(directive.CreatedAt) == "" {
		directive.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if strings.TrimSpace(directive.ExpiresAt) == "" {
		return false, tuskerError(errorInvalidArg, "run directive requires an expiry")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, directive.CreatedAt)
	if err != nil {
		return false, tuskerError(errorInvalidArg, "run directive has an invalid created_at")
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, directive.ExpiresAt)
	if err != nil {
		return false, tuskerError(errorInvalidArg, "run directive has an invalid expires_at")
	}
	if !expiresAt.After(createdAt) {
		return false, tuskerError(errorInvalidArg, "run directive expiry must be after creation")
	}
	directive.CreatedAt = createdAt.UTC().Format(time.RFC3339Nano)
	directive.ExpiresAt = expiresAt.UTC().Format(time.RFC3339Nano)
	directive.State = "queued"
	directive.Reason = ""
	result, err := s.exec(`INSERT INTO run_directives (project_id, record_id, actor, created_at, expires_at, state, reason, wave_id, authorization_fingerprint, wave_authorized_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		WHERE NOT EXISTS (
			SELECT 1 FROM runs WHERE project_id = ? AND record_id = ? AND lease_state IN ('claimed', 'running')
		)
		ON CONFLICT(project_id, record_id) DO UPDATE SET actor=excluded.actor, created_at=excluded.created_at, expires_at=excluded.expires_at, state=excluded.state, reason=excluded.reason, wave_id=excluded.wave_id, authorization_fingerprint=excluded.authorization_fingerprint, wave_authorized_at=excluded.wave_authorized_at
		WHERE run_directives.state != 'queued'
		   OR EXISTS (
			SELECT 1 FROM runs
			WHERE runs.project_id = excluded.project_id AND runs.record_id = excluded.record_id
			  AND julianday(run_directives.created_at) < julianday(runs.updated_at)
		   )`,
		directive.ProjectID, directive.RecordID, directive.Actor, directive.CreatedAt, directive.ExpiresAt, directive.State, directive.Reason, directive.WaveID, directive.AuthorizationFingerprint, directive.WaveAuthorizedAt,
		directive.ProjectID, directive.RecordID)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed > 0, err
}

// QueueWaveRunDirectives binds the existing one-shot task authority to one
// exact armed-wave fingerprint. The batch is atomic so Execute Wave cannot
// release only part of a reviewed DAG.
func (s *RuntimeStore) QueueWaveRunDirectives(projectID, waveID, fingerprint, authorizedAt, actor string, taskIDs []string, now time.Time, ttl time.Duration, enableProjectPolling bool) ([]string, []string, error) {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(waveID) == "" || strings.TrimSpace(fingerprint) == "" || strings.TrimSpace(authorizedAt) == "" || strings.TrimSpace(actor) == "" || len(taskIDs) == 0 || ttl <= 0 {
		return nil, nil, tuskerError(errorInvalidArg, "wave run directives require project, wave, fingerprint, actor, tasks, and expiry")
	}
	now = now.UTC()
	createdAt, expiresAt := now.Format(time.RFC3339Nano), now.Add(ttl).Format(time.RFC3339Nano)
	queued, already := []string{}, []string{}
	err := s.withBusyRetry(func() error {
		queued, already = nil, nil
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		scope := waveExecutionScope{WaveID: waveID, AuthorizationFingerprint: fingerprint, WaveAuthorizedAt: authorizedAt, ExpiresAt: expiresAt, EnabledProjectPolling: enableProjectPolling}
		var existingScopeJSON string
		if scanErr := tx.QueryRow(`SELECT value FROM daemon_settings WHERE key = ?`, waveExecutionScopeKey(projectID, waveID)).Scan(&existingScopeJSON); scanErr == nil {
			var existing waveExecutionScope
			if json.Unmarshal([]byte(existingScopeJSON), &existing) == nil && existing.WaveID == waveID && existing.AuthorizationFingerprint == fingerprint && existing.WaveAuthorizedAt == authorizedAt {
				scope.EnabledProjectPolling = scope.EnabledProjectPolling || existing.EnabledProjectPolling
			}
		} else if !errors.Is(scanErr, sql.ErrNoRows) {
			return scanErr
		}
		scopeJSON, err := json.Marshal(scope)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO daemon_settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, waveExecutionScopeKey(projectID, waveID), string(scopeJSON)); err != nil {
			return err
		}
		if enableProjectPolling {
			if _, err := tx.Exec(`UPDATE projects SET enabled = 1, health = ? WHERE project_id = ?`, string(projectHealthHealthy), projectID); err != nil {
				return err
			}
		}
		for _, taskID := range uniqueStrings(taskIDs) {
			var liveRuns int
			if err := tx.QueryRow(`SELECT COUNT(1) FROM runs WHERE project_id = ? AND record_id = ? AND lease_state IN ('claimed', 'running')`, projectID, taskID).Scan(&liveRuns); err != nil {
				return err
			}
			if liveRuns > 0 {
				already = append(already, taskID)
				continue
			}
			var state, existingWave, existingFingerprint, existingAuthorizedAt, existingExpiry string
			err := tx.QueryRow(`SELECT state, wave_id, authorization_fingerprint, wave_authorized_at, expires_at FROM run_directives WHERE project_id = ? AND record_id = ?`, projectID, taskID).Scan(&state, &existingWave, &existingFingerprint, &existingAuthorizedAt, &existingExpiry)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			active := false
			if err == nil && state == "queued" {
				if expiry, parseErr := time.Parse(time.RFC3339Nano, existingExpiry); parseErr == nil {
					active = expiry.After(now)
				}
			}
			if active {
				if existingWave != waveID {
					return tuskerError(errorInvalidTransition, taskID+" already has a different active execution directive")
				}
				if existingFingerprint == fingerprint && existingAuthorizedAt == authorizedAt {
					already = append(already, taskID)
					continue
				}
			}
			result, execErr := tx.Exec(`INSERT INTO run_directives (project_id, record_id, actor, created_at, expires_at, state, reason, wave_id, authorization_fingerprint, wave_authorized_at)
				VALUES (?, ?, ?, ?, ?, 'queued', '', ?, ?, ?)
				ON CONFLICT(project_id, record_id) DO UPDATE SET actor=excluded.actor, created_at=excluded.created_at, expires_at=excluded.expires_at, state='queued', reason='', wave_id=excluded.wave_id, authorization_fingerprint=excluded.authorization_fingerprint, wave_authorized_at=excluded.wave_authorized_at`,
				projectID, taskID, actor, createdAt, expiresAt, waveID, fingerprint, authorizedAt)
			if execErr != nil {
				return execErr
			}
			changed, rowsErr := result.RowsAffected()
			if rowsErr != nil {
				return rowsErr
			}
			if changed > 0 {
				queued = append(queued, taskID)
			} else {
				already = append(already, taskID)
			}
		}
		return tx.Commit()
	})
	return queued, already, err
}

func (s *RuntimeStore) ReplacePausedWaveDirectiveWithTaskDirective(projectID, recordID, waveID, fingerprint, authorizedAt, actor, taskFingerprint string, now time.Time, ttl time.Duration) (bool, error) {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(recordID) == "" || strings.TrimSpace(waveID) == "" || strings.TrimSpace(fingerprint) == "" || strings.TrimSpace(authorizedAt) == "" || strings.TrimSpace(actor) == "" || strings.TrimSpace(taskFingerprint) == "" || ttl <= 0 {
		return false, tuskerError(errorInvalidArg, "paused-wave directive replacement requires project, record, wave, fingerprints, authorized_at, actor, and expiry")
	}
	now = now.UTC()
	createdAt, expiresAt := now.Format(time.RFC3339Nano), now.Add(ttl).Format(time.RFC3339Nano)
	changed := false
	err := s.withBusyRetry(func() error {
		changed = false
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		result, err := tx.Exec(`UPDATE run_directives SET wave_id = '', authorization_fingerprint = ?, wave_authorized_at = '', actor = ?, created_at = ?, expires_at = ?, state = 'queued', reason = ''
			WHERE project_id = ? AND record_id = ? AND state = 'queued' AND wave_id = ? AND authorization_fingerprint = ? AND wave_authorized_at = ? AND julianday(expires_at) > julianday(?)`,
			taskFingerprint, actor, createdAt, expiresAt,
			projectID, recordID, waveID, fingerprint, authorizedAt, createdAt)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		changed = rows == 1
		return tx.Commit()
	})
	return changed, err
}

func (s *RuntimeStore) RunDirective(projectID, recordID string) (*RunDirective, error) {
	var directive RunDirective
	if err := s.queryRowScan(`SELECT project_id, record_id, actor, created_at, expires_at, state, reason, wave_id, authorization_fingerprint, wave_authorized_at FROM run_directives WHERE project_id = ? AND record_id = ?`, []any{projectID, recordID}, &directive.ProjectID, &directive.RecordID, &directive.Actor, &directive.CreatedAt, &directive.ExpiresAt, &directive.State, &directive.Reason, &directive.WaveID, &directive.AuthorizationFingerprint, &directive.WaveAuthorizedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if directive.State == "queued" && !runDirectiveActive(&directive, time.Now().UTC()) {
		if err := s.ExpireRunDirectives(time.Now().UTC()); err != nil {
			return nil, err
		}
		directive.State = "lapsed"
		directive.Reason = "daemon did not claim this one-shot run before it expired"
	}
	return &directive, nil
}

// ListActiveRunDirectives returns durable one-shot requests that have not
// expired. They are separate from run rows until the daemon consumes them, so
// project rebind preconditions must inspect this table explicitly.
func (s *RuntimeStore) ListActiveRunDirectives(projectID string, now time.Time) ([]RunDirective, error) {
	rows, err := s.query(`SELECT project_id, record_id, actor, created_at, expires_at, state, reason, wave_id, authorization_fingerprint, wave_authorized_at
		FROM run_directives
		WHERE project_id = ? AND state = 'queued' AND julianday(expires_at) > julianday(?)
		ORDER BY record_id`, projectID, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	return scanRunDirectives(rows)
}

func listActiveRunDirectivesTx(tx *sql.Tx, projectID string, now time.Time) ([]RunDirective, error) {
	rows, err := tx.Query(`SELECT project_id, record_id, actor, created_at, expires_at, state, reason, wave_id, authorization_fingerprint, wave_authorized_at
		FROM run_directives
		WHERE project_id = ? AND state = 'queued' AND julianday(expires_at) > julianday(?)
		ORDER BY record_id`, projectID, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	return scanRunDirectives(rows)
}

func scanRunDirectives(rows *sql.Rows) ([]RunDirective, error) {
	defer rows.Close()
	var directives []RunDirective
	for rows.Next() {
		var directive RunDirective
		if err := rows.Scan(&directive.ProjectID, &directive.RecordID, &directive.Actor, &directive.CreatedAt, &directive.ExpiresAt, &directive.State, &directive.Reason, &directive.WaveID, &directive.AuthorizationFingerprint, &directive.WaveAuthorizedAt); err != nil {
			return nil, err
		}
		directives = append(directives, directive)
	}
	return directives, rows.Err()
}

// LapseWaveRunDirective retires one queued wave directive that can never
// match its wave's current authorization.
func (s *RuntimeStore) LapseWaveRunDirective(projectID, waveID, recordID, reason string) error {
	_, err := s.exec(`UPDATE run_directives SET state = 'lapsed', reason = ? WHERE project_id = ? AND record_id = ? AND wave_id = ? AND state = 'queued'`, reason, projectID, recordID, waveID)
	return err
}

func (s *RuntimeStore) ExpireRunDirectives(now time.Time) error {
	_, err := s.exec(`UPDATE run_directives SET state = 'lapsed', reason = 'daemon did not claim this one-shot run before it expired' WHERE state = 'queued' AND julianday(expires_at) <= julianday(?)`, now.UTC().Format(time.RFC3339Nano))
	return err
}

func runDirectiveActive(directive *RunDirective, now time.Time) bool {
	if directive == nil || directive.State != "queued" {
		return false
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, directive.ExpiresAt)
	return err == nil && expiresAt.After(now)
}

// requeueUnstartedDirectedClaim recovers the narrow post-commit/pre-spawn
// window. The caller must first prove that no wrapper spawn event or terminal
// status exists. This transaction removes only the placeholder attempt intent
// and restores the consumed authorization for another daemon poll.
func (s *RuntimeStore) requeueUnstartedDirectedClaim(run RunStatus, now time.Time) (bool, error) {
	if run.ProjectID == "" || run.RecordID == "" || run.ActiveAttemptID == "" || run.LeaseGeneration <= 0 || run.ProcessPID != 0 {
		return false, nil
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	recovered := false
	err := s.withBusyRetry(func() error {
		recovered = false
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		var source, actor string
		if err := tx.QueryRow(`SELECT source, actor FROM run_authorizations WHERE project_id = ? AND record_id = ? AND lease_generation = ?`, run.ProjectID, run.RecordID, run.LeaseGeneration).Scan(&source, &actor); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if source != "human_run_directive" {
			return nil
		}
		var attemptPID int
		if err := tx.QueryRow(`SELECT process_pid FROM attempts WHERE attempt_id = ? AND project_id = ? AND record_id = ?`, run.ActiveAttemptID, run.ProjectID, run.RecordID).Scan(&attemptPID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if attemptPID != 0 {
			return nil
		}
		result, err := tx.Exec(`UPDATE runs SET lease_state = 'unclaimed', lease_owner = '', lease_expires_at = '', lease_host = '',
			active_attempt_id = '', workspace_path = '', session_ref = '', process_pid = 0, process_pgid = 0,
			process_started_at = '', prompt_path = '', event_sink_path = '', raw_log_path = '', status_path = '',
			first_event_at = '', last_heartbeat_at = '', next_retry_at = '', terminal = 0,
			attempt_count = CASE WHEN attempt_count > 0 THEN attempt_count - 1 ELSE 0 END,
			last_error = 'recovered unstarted one-shot run; queued for daemon dispatch', updated_at = ?
			WHERE project_id = ? AND record_id = ? AND lease_state = 'claimed' AND lease_owner = ?
				AND lease_generation = ? AND process_pid = 0 AND active_attempt_id = ?`,
			now.Format(time.RFC3339Nano), run.ProjectID, run.RecordID, run.ActiveAttemptID, run.LeaseGeneration, run.ActiveAttemptID)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return nil
		}
		if _, err := tx.Exec(`DELETE FROM attempts WHERE attempt_id = ? AND project_id = ? AND record_id = ? AND process_pid = 0`, run.ActiveAttemptID, run.ProjectID, run.RecordID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM run_authorizations WHERE project_id = ? AND record_id = ? AND lease_generation = ?`, run.ProjectID, run.RecordID, run.LeaseGeneration); err != nil {
			return err
		}
		if directiveResult, err := tx.Exec(`UPDATE run_directives SET state = 'queued', actor = ?, created_at = ?, expires_at = ?, reason = 'recovered before runner spawn'
			WHERE project_id = ? AND record_id = ? AND state = 'consumed'`, actor, now.Format(time.RFC3339Nano), now.Add(10*time.Minute).Format(time.RFC3339Nano), run.ProjectID, run.RecordID); err != nil {
			return err
		} else if directiveRows, err := directiveResult.RowsAffected(); err != nil {
			return err
		} else if directiveRows == 0 {
			return nil
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		recovered = true
		return nil
	})
	return recovered, err
}

// checkpointCodexCloudTaskStarted adopts the provider operation identity from
// the durable event ledger into the claimed run and attempt. Codex Cloud has
// no local process to register, so this transaction is the recovery fence for
// the daemon's post-launch/pre-persistence gap. A lease or operation-identity
// mismatch is never repaired by overwriting the newer owner; the caller must
// then leave the claim fenced instead of redispatching an unknown operation.
func (s *RuntimeStore) checkpointCodexCloudTaskStarted(run RunStatus, checkpoint codexCloudTaskStartedCheckpoint, now time.Time) (bool, error) {
	if s == nil || s.db == nil || strings.TrimSpace(run.ProjectID) == "" || strings.TrimSpace(run.RecordID) == "" || strings.TrimSpace(run.ActiveAttemptID) == "" || run.LeaseGeneration <= 0 || strings.TrimSpace(run.LeaseOwner) == "" || strings.TrimSpace(checkpoint.TaskID) == "" {
		return false, tuskerError(errorInvalidArg, "codex cloud checkpoint requires project, task, attempt, lease owner/generation, and cloud task id")
	}
	if !runUsesCodexCloud(run) {
		// Named runner profiles preserve their configured alias in the run. A
		// durable provider reservation is the store-level proof that the alias
		// was admitted through the external-provider path.
		reservationKey, err := s.ProviderIdempotencyKeyForAttempt(run.ProjectID, run.RecordID, run.ActiveAttemptID)
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(reservationKey) == "" {
			return false, tuskerError(errorInvalidArg, "codex cloud checkpoint requires the codex_cloud runner or a provider reservation")
		}
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	updatedAt := now.Format(time.RFC3339Nano)
	eventAt := firstNonEmpty(strings.TrimSpace(checkpoint.At), updatedAt)
	checkpoint.TaskID = strings.TrimSpace(checkpoint.TaskID)
	persisted := false
	err := s.withBusyRetry(func() error {
		persisted = false
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()

		var currentTaskID, currentStatus, currentEnvironment string
		var currentAttemptNumber int
		var leaseState, leaseOwner, activeAttemptID string
		var leaseGeneration, processPID int
		if err := tx.QueryRow(`SELECT lease_state, lease_owner, lease_generation, active_attempt_id, process_pid,
			cloud_task_id, cloud_status, cloud_environment_id, cloud_attempt_number
			FROM runs WHERE project_id = ? AND record_id = ?`, run.ProjectID, run.RecordID).Scan(
			&leaseState, &leaseOwner, &leaseGeneration, &activeAttemptID, &processPID,
			&currentTaskID, &currentStatus, &currentEnvironment, &currentAttemptNumber); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("codex cloud checkpoint run disappeared")
			}
			return err
		}
		if leaseState != string(LeaseStateClaimed) || leaseOwner != run.LeaseOwner || leaseGeneration != run.LeaseGeneration || activeAttemptID != run.ActiveAttemptID || processPID != 0 {
			return nil
		}
		if currentTaskID != "" && currentTaskID != checkpoint.TaskID {
			return fmt.Errorf("codex cloud checkpoint task id %q conflicts with stored task id %q", checkpoint.TaskID, currentTaskID)
		}
		var attemptTaskID, attemptStatus, attemptEnvironment string
		var attemptNumber, attemptPID int
		if err := tx.QueryRow(`SELECT cloud_task_id, cloud_status, cloud_environment_id, cloud_attempt_number, process_pid
			FROM attempts WHERE attempt_id = ? AND project_id = ? AND record_id = ?`, run.ActiveAttemptID, run.ProjectID, run.RecordID).Scan(
			&attemptTaskID, &attemptStatus, &attemptEnvironment, &attemptNumber, &attemptPID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("codex cloud checkpoint attempt %q is missing", run.ActiveAttemptID)
			}
			return err
		}
		if attemptPID != 0 {
			return nil
		}
		if attemptTaskID != "" && attemptTaskID != checkpoint.TaskID {
			return fmt.Errorf("codex cloud checkpoint task id %q conflicts with attempt task id %q", checkpoint.TaskID, attemptTaskID)
		}

		mergedStatus := firstNonEmpty(strings.TrimSpace(checkpoint.Status), currentStatus, attemptStatus)
		mergedEnvironment := firstNonEmpty(strings.TrimSpace(checkpoint.EnvironmentID), currentEnvironment, attemptEnvironment)
		mergedAttemptNumber := checkpoint.AttemptNumber
		if mergedAttemptNumber <= 0 {
			mergedAttemptNumber = currentAttemptNumber
		}
		if mergedAttemptNumber <= 0 {
			mergedAttemptNumber = attemptNumber
		}
		changed := currentTaskID != checkpoint.TaskID || attemptTaskID != checkpoint.TaskID || currentStatus != mergedStatus || currentEnvironment != mergedEnvironment || currentAttemptNumber != mergedAttemptNumber
		result, err := tx.Exec(`UPDATE runs SET cloud_task_id = ?, cloud_status = ?, cloud_environment_id = ?, cloud_attempt_number = ?,
			last_event_at = ?, first_event_at = CASE WHEN first_event_at = '' THEN ? ELSE first_event_at END,
			last_heartbeat_at = ?, updated_at = ?
			WHERE project_id = ? AND record_id = ? AND lease_state = 'claimed' AND lease_owner = ?
			AND lease_generation = ? AND active_attempt_id = ? AND process_pid = 0`,
			checkpoint.TaskID, mergedStatus, mergedEnvironment, mergedAttemptNumber,
			eventAt, eventAt, eventAt, updatedAt,
			run.ProjectID, run.RecordID, run.LeaseOwner, run.LeaseGeneration, run.ActiveAttemptID)
		if err != nil {
			return err
		}
		if rows, err := result.RowsAffected(); err != nil {
			return err
		} else if rows == 0 {
			return nil
		}
		result, err = tx.Exec(`UPDATE attempts SET cloud_task_id = ?, cloud_status = ?, cloud_environment_id = ?, cloud_attempt_number = ?
			WHERE attempt_id = ? AND project_id = ? AND record_id = ? AND process_pid = 0`,
			checkpoint.TaskID, mergedStatus, mergedEnvironment, mergedAttemptNumber,
			run.ActiveAttemptID, run.ProjectID, run.RecordID)
		if err != nil {
			return err
		}
		if rows, err := result.RowsAffected(); err != nil {
			return err
		} else if rows == 0 {
			return fmt.Errorf("codex cloud checkpoint attempt %q disappeared during adoption", run.ActiveAttemptID)
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		persisted = changed
		return nil
	})
	return persisted, err
}

// registerRunnerWrapperSpawn is the durable handoff from a committed attempt
// intent to a real wrapper process. It races recovery inside SQLite: if
// recovery removed the placeholder first, registration returns false and the
// wrapper must exit before launching its child; if registration wins, the
// non-zero attempt PID makes recovery ineligible.
func (s *RuntimeStore) registerRunnerWrapperSpawn(req StartRequest, pid, pgid int, processStartedAt string) (bool, error) {
	if req.ProjectID == "" || req.RecordID == "" || req.AttemptID == "" || req.LeaseGeneration <= 0 || pid <= 0 {
		return false, tuskerError(errorInvalidArg, "wrapper spawn registration requires project, task, attempt, lease generation, and pid")
	}
	registered := false
	err := s.withBusyRetry(func() error {
		registered = false
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		// process_pid = pid (not just 0) accepts the benign write race where the
		// daemon persisted the wrapper's own PID before the wrapper registered it:
		// re-registering the identical PID is idempotent. A different PID or a
		// recovered/replaced claim (stale lease generation, mismatched attempt
		// identity) still fails these predicates and returns unregistered.
		attemptResult, err := tx.Exec(`UPDATE attempts SET process_pid = ?
			WHERE attempt_id = ? AND project_id = ? AND record_id = ? AND (process_pid = 0 OR process_pid = ?)
				AND EXISTS (SELECT 1 FROM runs WHERE project_id = ? AND record_id = ?
					AND active_attempt_id = ? AND lease_owner = ? AND lease_generation = ?
					AND lease_state IN ('claimed','running') AND (process_pid = 0 OR process_pid = ?))`,
			pid, req.AttemptID, req.ProjectID, req.RecordID, pid,
			req.ProjectID, req.RecordID, req.AttemptID, req.AttemptID, req.LeaseGeneration, pid)
		if err != nil {
			return err
		}
		attemptRows, err := attemptResult.RowsAffected()
		if err != nil {
			return err
		}
		if attemptRows == 0 {
			return nil
		}
		runResult, err := tx.Exec(`UPDATE runs SET process_pid = ?, process_pgid = ?, process_started_at = ?, updated_at = ?
			WHERE project_id = ? AND record_id = ? AND active_attempt_id = ? AND lease_owner = ?
				AND lease_generation = ? AND lease_state IN ('claimed','running') AND (process_pid = 0 OR process_pid = ?)`,
			pid, pgid, processStartedAt, time.Now().UTC().Format(time.RFC3339Nano),
			req.ProjectID, req.RecordID, req.AttemptID, req.AttemptID, req.LeaseGeneration, pid)
		if err != nil {
			return err
		}
		runRows, err := runResult.RowsAffected()
		if err != nil {
			return err
		}
		if runRows == 0 {
			return nil
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		registered = true
		return nil
	})
	return registered, err
}

func (s *RuntimeStore) UpsertRun(run RunStatus) error {
	if run.ReasonCode != "" {
		if _, ok := runFailureReason(RunFailureReasonCode(run.ReasonCode)); !ok {
			return tuskerError(errorInvalidArg, "unknown run failure reason code: "+run.ReasonCode)
		}
	}
	if run.LeaseState == "" {
		run.LeaseState = string(LeaseStateUnclaimed)
	}
	if run.AttemptOutcome == "" {
		run.AttemptOutcome = string(AttemptOutcomeNone)
	}
	if strings.TrimSpace(run.UpdatedAt) == "" {
		run.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.exec(`INSERT INTO runs (
		project_id, record_id, item_id, runner, runner_profile, runner_harness, runner_model, runner_effort, runner_fallback_reason, worker_policy_fingerprint, execute_policy_fingerprint, lane, lease_state, lease_owner, lease_generation, lease_expires_at, lease_host, attempt_outcome, active_attempt_id, workspace_path, session_ref, cloud_task_id, cloud_status, cloud_environment_id, cloud_attempt_number, pull_request_url, apply_ref, logs_summary, final_summary, process_pid, process_pgid, process_started_at, prompt_path, event_sink_path, raw_log_path, status_path, work_revision, attempt_count, next_retry_at, last_error, reason_code, infrastructure_json, last_event_at, first_event_at, last_heartbeat_at, terminal, started_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(project_id, record_id) DO UPDATE SET
		item_id=excluded.item_id,
		runner=excluded.runner,
		runner_profile=excluded.runner_profile,
		runner_harness=excluded.runner_harness,
		runner_model=excluded.runner_model,
		runner_effort=excluded.runner_effort,
		runner_fallback_reason=excluded.runner_fallback_reason,
		worker_policy_fingerprint=excluded.worker_policy_fingerprint,
		execute_policy_fingerprint=excluded.execute_policy_fingerprint,
		lane=excluded.lane,
		lease_state=excluded.lease_state,
		lease_owner=excluded.lease_owner,
		lease_generation=excluded.lease_generation,
		lease_expires_at=excluded.lease_expires_at,
		lease_host=excluded.lease_host,
		attempt_outcome=excluded.attempt_outcome,
		active_attempt_id=excluded.active_attempt_id,
		workspace_path=excluded.workspace_path,
		session_ref=excluded.session_ref,
		cloud_task_id=excluded.cloud_task_id,
		cloud_status=excluded.cloud_status,
		cloud_environment_id=excluded.cloud_environment_id,
		cloud_attempt_number=excluded.cloud_attempt_number,
		pull_request_url=excluded.pull_request_url,
		apply_ref=excluded.apply_ref,
		logs_summary=excluded.logs_summary,
		final_summary=excluded.final_summary,
		process_pid=excluded.process_pid,
		process_pgid=excluded.process_pgid,
		process_started_at=excluded.process_started_at,
		prompt_path=excluded.prompt_path,
		event_sink_path=excluded.event_sink_path,
		raw_log_path=excluded.raw_log_path,
		status_path=excluded.status_path,
		work_revision=excluded.work_revision,
		attempt_count=excluded.attempt_count,
		next_retry_at=excluded.next_retry_at,
		last_error=excluded.last_error,
		reason_code=excluded.reason_code,
		infrastructure_json=excluded.infrastructure_json,
		last_event_at=excluded.last_event_at,
		first_event_at=excluded.first_event_at,
		last_heartbeat_at=excluded.last_heartbeat_at,
		terminal=excluded.terminal,
		started_at=excluded.started_at,
		updated_at=excluded.updated_at`,
		run.ProjectID, run.RecordID, run.ItemID, run.Runner, run.RunnerProfile, run.RunnerHarness, run.RunnerModel, run.RunnerEffort, run.RunnerFallbackReason, run.WorkerPolicyFP, run.ExecutePolicyFP, run.Lane, run.LeaseState, run.LeaseOwner, run.LeaseGeneration, run.LeaseExpiresAt, run.LeaseHost, run.AttemptOutcome, run.ActiveAttemptID, run.WorkspacePath, run.SessionRef, run.CloudTaskID, run.CloudStatus, run.CloudEnvironmentID, run.CloudAttemptNumber, run.PullRequestURL, run.ApplyRef, run.LogsSummary, run.FinalSummary, run.ProcessPID, run.ProcessPGID, run.ProcessStartedAt, run.PromptPath, run.EventSinkPath, run.RawLogPath, run.StatusPath, run.WorkRevision, run.AttemptCount, run.NextRetryAt, run.LastError, run.ReasonCode, marshalRunInfrastructure(run.Infrastructure), run.LastEventAt, run.FirstEventAt, run.LastHeartbeatAt, boolToInt(run.Terminal), run.StartedAt, run.UpdatedAt)
	if err != nil || runConsumesDispatchCapacity(run) {
		return err
	}
	return s.releaseInactiveTaskResourceLeases(run.ProjectID, run.RecordID, "run no longer owns dispatch capacity", time.Now().UTC())
}

var runtimeRunMutableColumns = []string{
	"item_id", "runner", "runner_profile", "runner_harness", "runner_model", "runner_effort", "runner_fallback_reason",
	"worker_policy_fingerprint", "execute_policy_fingerprint",
	"lane", "lease_state", "lease_owner", "lease_generation",
	"lease_expires_at", "lease_host", "attempt_outcome", "active_attempt_id",
	"workspace_path", "session_ref", "cloud_task_id", "cloud_status",
	"cloud_environment_id", "cloud_attempt_number", "pull_request_url", "apply_ref",
	"logs_summary", "final_summary", "process_pid", "process_pgid", "process_started_at",
	"prompt_path", "event_sink_path", "raw_log_path", "status_path", "work_revision",
	"attempt_count", "next_retry_at", "last_error", "reason_code", "infrastructure_json", "last_event_at", "first_event_at",
	"last_heartbeat_at", "terminal", "started_at", "updated_at",
}

func normalizeRuntimeRunWrite(run RunStatus) RunStatus {
	if run.LeaseState == "" {
		run.LeaseState = string(LeaseStateUnclaimed)
	}
	if run.AttemptOutcome == "" {
		run.AttemptOutcome = string(AttemptOutcomeNone)
	}
	if strings.TrimSpace(run.UpdatedAt) == "" {
		run.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return run
}

func runtimeRunMutableValues(run RunStatus) []any {
	return []any{
		run.ItemID, run.Runner, run.RunnerProfile, run.RunnerHarness, run.RunnerModel, run.RunnerEffort, run.RunnerFallbackReason,
		run.WorkerPolicyFP, run.ExecutePolicyFP,
		run.Lane, run.LeaseState, run.LeaseOwner, run.LeaseGeneration,
		run.LeaseExpiresAt, run.LeaseHost, run.AttemptOutcome, run.ActiveAttemptID,
		run.WorkspacePath, run.SessionRef, run.CloudTaskID, run.CloudStatus,
		run.CloudEnvironmentID, run.CloudAttemptNumber, run.PullRequestURL, run.ApplyRef,
		run.LogsSummary, run.FinalSummary, run.ProcessPID, run.ProcessPGID, run.ProcessStartedAt,
		run.PromptPath, run.EventSinkPath, run.RawLogPath, run.StatusPath, run.WorkRevision,
		run.AttemptCount, run.NextRetryAt, run.LastError, run.ReasonCode, marshalRunInfrastructure(run.Infrastructure), run.LastEventAt, run.FirstEventAt,
		run.LastHeartbeatAt, boolToInt(run.Terminal), run.StartedAt, run.UpdatedAt,
	}
}

func runtimeRunChangedColumns(expected, actual RunStatus) []string {
	expectedValues := runtimeRunMutableValues(expected)
	actualValues := runtimeRunMutableValues(actual)
	changed := make([]string, 0)
	for index, column := range runtimeRunMutableColumns {
		if !reflect.DeepEqual(expectedValues[index], actualValues[index]) {
			changed = append(changed, column)
		}
	}
	return changed
}

func runtimeRunChangesCompatible(before, intended, current RunStatus) bool {
	beforeValues := runtimeRunMutableValues(before)
	intendedValues := runtimeRunMutableValues(intended)
	currentValues := runtimeRunMutableValues(current)
	changed := false
	for index := range runtimeRunMutableColumns {
		if reflect.DeepEqual(beforeValues[index], currentValues[index]) {
			continue
		}
		changed = true
		if !reflect.DeepEqual(intendedValues[index], currentValues[index]) {
			return false
		}
	}
	return changed
}

func runtimeRunSnapshotUpdate(expected, updated RunStatus) (string, []any) {
	assignments := make([]string, 0, len(runtimeRunMutableColumns))
	predicates := make([]string, 0, len(runtimeRunMutableColumns))
	for _, column := range runtimeRunMutableColumns {
		assignments = append(assignments, column+" = ?")
		predicates = append(predicates, column+" = ?")
	}
	query := `UPDATE runs SET ` + strings.Join(assignments, ", ") +
		` WHERE project_id = ? AND record_id = ? AND ` + strings.Join(predicates, " AND ")
	args := runtimeRunMutableValues(updated)
	args = append(args, expected.ProjectID, expected.RecordID)
	args = append(args, runtimeRunMutableValues(expected)...)
	return query, args
}

func runtimeRunInsert(run RunStatus) (string, []any) {
	columns := append([]string{"project_id", "record_id"}, runtimeRunMutableColumns...)
	placeholders := make([]string, len(columns))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	query := `INSERT INTO runs (` + strings.Join(columns, ", ") + `) VALUES (` +
		strings.Join(placeholders, ", ") + `) ON CONFLICT(project_id, record_id) DO NOTHING`
	args := []any{run.ProjectID, run.RecordID}
	args = append(args, runtimeRunMutableValues(run)...)
	return query, args
}

// UpsertRunIfSnapshot is the daemon-poll write path. Existing rows are updated
// only when every stored field still matches the row PollOnce read; absent rows
// are inserted only if no concurrent writer created them first.
func (s *RuntimeStore) UpsertRunIfSnapshot(expected, updated RunStatus) (bool, error) {
	if updated.ReasonCode != "" {
		if _, ok := runFailureReason(RunFailureReasonCode(updated.ReasonCode)); !ok {
			return false, tuskerError(errorInvalidArg, "unknown run failure reason code: "+updated.ReasonCode)
		}
	}
	updated = normalizeRuntimeRunWrite(updated)
	if strings.TrimSpace(updated.ProjectID) == "" || strings.TrimSpace(updated.RecordID) == "" {
		return false, tuskerError(errorInvalidArg, "conditional run update requires project_id and record_id")
	}
	var query string
	var args []any
	if strings.TrimSpace(expected.ProjectID) == "" && strings.TrimSpace(expected.RecordID) == "" {
		query, args = runtimeRunInsert(updated)
	} else {
		query, args = runtimeRunSnapshotUpdate(expected, updated)
	}
	result, err := s.exec(query, args...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 && !runConsumesDispatchCapacity(updated) {
		if err := s.releaseInactiveTaskResourceLeases(updated.ProjectID, updated.RecordID, "run reconciliation released dispatch capacity", time.Now().UTC()); err != nil {
			return false, err
		}
	}
	return affected > 0, nil
}

func (s *RuntimeStore) RunMatchesSnapshot(run RunStatus) (bool, error) {
	predicates := make([]string, 0, len(runtimeRunMutableColumns))
	for _, column := range runtimeRunMutableColumns {
		predicates = append(predicates, column+" = ?")
	}
	query := `SELECT COUNT(1) FROM runs WHERE project_id = ? AND record_id = ? AND ` + strings.Join(predicates, " AND ")
	args := []any{run.ProjectID, run.RecordID}
	args = append(args, runtimeRunMutableValues(run)...)
	var count int
	if err := s.queryRowScan(query, args, &count); err != nil {
		return false, err
	}
	return count == 1, nil
}

// RedriveRunIfSnapshot commits the queued run transition and budget-window
// reset in one transaction. A concurrent claim makes the snapshot update miss,
// and neither half of the redrive is persisted.
func (s *RuntimeStore) RedriveRunIfSnapshot(expected, redriven RunStatus, reset BudgetRedriveRecord) (bool, error) {
	if strings.TrimSpace(expected.ProjectID) == "" || strings.TrimSpace(expected.RecordID) == "" {
		return false, tuskerError(errorInvalidArg, "conditional redrive requires project_id and record_id")
	}
	redriven = normalizeRuntimeRunWrite(redriven)
	raw, err := json.Marshal(reset)
	if err != nil {
		return false, err
	}
	query, args := runtimeRunSnapshotUpdate(expected, redriven)
	matched := false
	err = s.withBusyRetry(func() error {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		result, err := tx.Exec(query, args...)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			matched = false
			return nil
		}
		if _, err := tx.Exec(`INSERT INTO daemon_settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`,
			budgetRedriveSettingKey(expected.ProjectID, expected.RecordID), string(raw)); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		matched = true
		return nil
	})
	return matched, err
}

// UpsertRunPreservingLease inserts the run row if it is absent (same columns and
// defaults as UpsertRun) but, on conflict, updates ONLY the dispatch-intent
// columns (item_id, runner, lane, work_revision, updated_at). It deliberately
// leaves the live lease/process/session/outcome/cloud/summary columns of the
// stored row untouched so a pre-dispatch publish of a (possibly stale) prepped
// run cannot clobber a concurrent operator stop or a bumped lease generation,
// keeping dispatchRun's ClaimRunLease CAS honest against the true stored lease.
func (s *RuntimeStore) UpsertRunPreservingLease(run RunStatus) error {
	if run.LeaseState == "" {
		run.LeaseState = string(LeaseStateUnclaimed)
	}
	if run.AttemptOutcome == "" {
		run.AttemptOutcome = string(AttemptOutcomeNone)
	}
	if strings.TrimSpace(run.UpdatedAt) == "" {
		run.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.exec(`INSERT INTO runs (
		project_id, record_id, item_id, runner, runner_profile, runner_harness, runner_model, runner_effort, runner_fallback_reason, worker_policy_fingerprint, execute_policy_fingerprint, lane, lease_state, lease_owner, lease_generation, lease_expires_at, lease_host, attempt_outcome, active_attempt_id, workspace_path, session_ref, cloud_task_id, cloud_status, cloud_environment_id, cloud_attempt_number, pull_request_url, apply_ref, logs_summary, final_summary, process_pid, process_pgid, process_started_at, prompt_path, event_sink_path, raw_log_path, status_path, work_revision, attempt_count, next_retry_at, last_error, infrastructure_json, last_event_at, first_event_at, last_heartbeat_at, terminal, started_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(project_id, record_id) DO UPDATE SET
		item_id=excluded.item_id,
		runner=excluded.runner,
		runner_profile=excluded.runner_profile,
		runner_harness=excluded.runner_harness,
		runner_model=excluded.runner_model,
		runner_effort=excluded.runner_effort,
		runner_fallback_reason=excluded.runner_fallback_reason,
		lane=excluded.lane,
		work_revision=excluded.work_revision,
		updated_at=excluded.updated_at`,
		run.ProjectID, run.RecordID, run.ItemID, run.Runner, run.RunnerProfile, run.RunnerHarness, run.RunnerModel, run.RunnerEffort, run.RunnerFallbackReason, run.WorkerPolicyFP, run.ExecutePolicyFP, run.Lane, run.LeaseState, run.LeaseOwner, run.LeaseGeneration, run.LeaseExpiresAt, run.LeaseHost, run.AttemptOutcome, run.ActiveAttemptID, run.WorkspacePath, run.SessionRef, run.CloudTaskID, run.CloudStatus, run.CloudEnvironmentID, run.CloudAttemptNumber, run.PullRequestURL, run.ApplyRef, run.LogsSummary, run.FinalSummary, run.ProcessPID, run.ProcessPGID, run.ProcessStartedAt, run.PromptPath, run.EventSinkPath, run.RawLogPath, run.StatusPath, run.WorkRevision, run.AttemptCount, run.NextRetryAt, run.LastError, marshalRunInfrastructure(run.Infrastructure), run.LastEventAt, run.FirstEventAt, run.LastHeartbeatAt, boolToInt(run.Terminal), run.StartedAt, run.UpdatedAt)
	return err
}

func marshalRunInfrastructure(block *RunnerInfrastructureBlock) string {
	if block == nil {
		return ""
	}
	raw, err := json.Marshal(block)
	if err != nil {
		return ""
	}
	return string(raw)
}

type RuntimeLeaseRenewal struct {
	ProjectID      string
	RecordID       string
	Owner          string
	Generation     int
	TTL            time.Duration
	Now            time.Time
	Dispatchable   bool
	ProcessPID     int
	ProcessPGID    int
	ProcessStarted string
}

type RuntimeLeaseClaimPrecondition struct {
	ExpectedLeaseState      LeaseState
	ExpectedOwner           string
	ExpectedLeaseGeneration int
	ExpectedWorkRevision    int
	ProjectConcurrencyLimit int
}

func externalThreadReservationCountTx(tx *sql.Tx, projectID, recordID string) (int, error) {
	var reservations, legacyJobs int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM attempts
		WHERE project_id = ? AND record_id = ? AND provider_idempotency_key != ''`, projectID, recordID).Scan(&reservations); err != nil {
		return 0, err
	}
	if err := tx.QueryRow(`SELECT COUNT(DISTINCT event.job_id) FROM external_loop_events event
		WHERE event.project_id = ? AND event.record_id = ? AND event.job_id != ''
		AND NOT EXISTS (
			SELECT 1 FROM attempts attempt
			WHERE attempt.project_id = event.project_id AND attempt.record_id = event.record_id
			AND attempt.cloud_task_id = event.job_id
		)`, projectID, recordID).Scan(&legacyJobs); err != nil {
		return 0, err
	}
	return reservations + legacyJobs, nil
}

func (s *RuntimeStore) ExternalThreadReservationCount(projectID, recordID string) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	return externalThreadReservationCountTx(tx, projectID, recordID)
}

func (s *RuntimeStore) ProviderIdempotencyKeyForAttempt(projectID, recordID, attemptID string) (string, error) {
	var key string
	err := s.queryRowScan(`SELECT provider_idempotency_key FROM attempts
		WHERE project_id = ? AND record_id = ? AND attempt_id = ?`, []any{projectID, recordID, attemptID}, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return strings.TrimSpace(key), err
}

func (s *RuntimeStore) ClaimRunLease(projectID, recordID, owner string, generation int, ttl time.Duration, now time.Time, dispatchable bool, handRun bool, precondition RuntimeLeaseClaimPrecondition) (bool, error) {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(recordID) == "" {
		return false, tuskerError(errorInvalidArg, "lease claim requires project_id and record_id")
	}
	if strings.TrimSpace(owner) == "" {
		return false, tuskerError(errorInvalidArg, "lease claim requires owner")
	}
	if generation <= 0 {
		return false, tuskerError(errorInvalidArg, "lease claim requires generation")
	}
	if !dispatchable {
		return false, nil
	}
	expectedLeaseState := strings.TrimSpace(string(precondition.ExpectedLeaseState))
	if expectedLeaseState == "" {
		return false, tuskerError(errorInvalidArg, "lease claim requires expected lease state")
	}
	if ttl <= 0 {
		ttl = defaultRunLeaseTTL
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	query := `UPDATE runs
		SET lease_state = 'claimed',
			lease_owner = ?,
			lease_generation = ?,
			lease_expires_at = ?,
			lease_host = ?,
			last_heartbeat_at = ?,
			updated_at = ?,
			hand_run = ?
		WHERE project_id = ? AND record_id = ?
			-- Legacy and low-level callers can own runs before registration.
			-- Once a project is registered, however, its enabled bit is an
			-- authoritative lease fence (notably across project rebinds).
			AND (
				NOT EXISTS (SELECT 1 FROM projects project WHERE project.project_id = runs.project_id)
				OR EXISTS (SELECT 1 FROM projects project WHERE project.project_id = runs.project_id AND project.enabled = 1)
			)
			AND lease_state NOT IN ('claimed', 'running')
			AND lease_state = ?
			AND lease_owner = ?
			AND lease_generation = ?
			AND work_revision = ?
			AND (? <= 0 OR (SELECT COUNT(1) FROM runs active WHERE active.project_id = ? AND active.lease_state IN ('claimed','running')) < ?)`
	params := []any{
		owner, generation, now.Add(ttl).Format(time.RFC3339), runtimeLeaseHost(), now.Format(time.RFC3339), now.Format(time.RFC3339), boolToInt(handRun),
		projectID, recordID, expectedLeaseState, precondition.ExpectedOwner,
		precondition.ExpectedLeaseGeneration, precondition.ExpectedWorkRevision,
		precondition.ProjectConcurrencyLimit, projectID, precondition.ProjectConcurrencyLimit,
	}
	result, err := s.exec(query, params...)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// claimRunLeaseWithDaemonAttempt is the ordinary daemon dispatch boundary. It
// commits lease, authorization, and the parent-bound review intent together so
// a successful reviewer proposal always has one durable implementation parent.
func (s *RuntimeStore) claimRunLeaseWithDaemonAttempt(run RunStatus, owner string, generation int, ttl time.Duration, now time.Time, precondition RuntimeLeaseClaimPrecondition, auth RunAuthorization, attempt RunAttempt) (bool, error) {
	if strings.TrimSpace(run.ProjectID) == "" || strings.TrimSpace(run.RecordID) == "" || strings.TrimSpace(owner) == "" || generation <= 0 || strings.TrimSpace(attempt.AttemptID) == "" || attempt.AttemptID != owner {
		return false, tuskerError(errorInvalidArg, "daemon lease claim requires project, task, owner, generation, and matching attempt")
	}
	expectedLeaseState := strings.TrimSpace(string(precondition.ExpectedLeaseState))
	if expectedLeaseState == "" {
		return false, tuskerError(errorInvalidArg, "daemon lease claim requires expected lease state")
	}
	if ttl <= 0 {
		ttl = defaultRunLeaseTTL
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	createdAt := now.Format(time.RFC3339Nano)
	auth.ProjectID, auth.RecordID, auth.LeaseGeneration = run.ProjectID, run.RecordID, generation
	auth.Actor, auth.Source, auth.CreatedAt = firstNonEmpty(strings.TrimSpace(auth.Actor), owner), firstNonEmpty(strings.TrimSpace(auth.Source), "daemon_auto"), createdAt
	attempt.ProjectID, attempt.RecordID, attempt.AttemptID = run.ProjectID, run.RecordID, owner
	attempt.ItemID = firstNonEmpty(attempt.ItemID, run.ItemID)
	attempt.Runner, attempt.Lane = firstNonEmpty(attempt.Runner, run.Runner), firstNonEmpty(attempt.Lane, run.Lane, runLaneExecute)
	attempt.WorkRevision, attempt.Outcome, attempt.StartedAt = run.WorkRevision, firstNonEmpty(attempt.Outcome, string(AttemptOutcomeNone)), firstNonEmpty(attempt.StartedAt, createdAt)
	claimed := false
	err := s.withBusyRetry(func() error {
		claimed = false
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if attempt.ProviderIdempotencyKey != "" && attempt.ExternalThreadCap > 0 {
			count, err := externalThreadReservationCountTx(tx, run.ProjectID, run.RecordID)
			if err != nil {
				return err
			}
			if count >= attempt.ExternalThreadCap {
				return nil
			}
		}
		result, err := tx.Exec(`UPDATE runs
			SET lease_state = 'claimed', lease_owner = ?, lease_generation = ?, lease_expires_at = ?, lease_host = ?,
				last_heartbeat_at = ?, updated_at = ?, hand_run = 0, attempt_count = ?, active_attempt_id = ?,
				runner = ?, runner_profile = ?, runner_harness = ?, runner_model = ?, runner_effort = ?,
				worker_policy_fingerprint = ?, execute_policy_fingerprint = ?, lane = ?,
				started_at = CASE WHEN started_at = '' THEN ? ELSE started_at END, last_event_at = ?
			WHERE project_id = ? AND record_id = ?
				AND (NOT EXISTS (SELECT 1 FROM projects project WHERE project.project_id = runs.project_id)
					OR EXISTS (SELECT 1 FROM projects project WHERE project.project_id = runs.project_id AND project.enabled = 1))
				AND lease_state NOT IN ('claimed', 'running') AND lease_state = ? AND lease_owner = ?
				AND lease_generation = ? AND work_revision = ?
				AND (? <= 0 OR (SELECT COUNT(1) FROM runs active WHERE active.project_id = ? AND active.lease_state IN ('claimed','running')) < ?)`,
			owner, generation, now.Add(ttl).Format(time.RFC3339Nano), runtimeLeaseHost(), createdAt, createdAt,
			run.AttemptCount+1, owner, attempt.Runner, run.RunnerProfile, run.RunnerHarness, run.RunnerModel, run.RunnerEffort,
			attempt.WorkerPolicyFP, run.ExecutePolicyFP, attempt.Lane, attempt.StartedAt, createdAt,
			run.ProjectID, run.RecordID, expectedLeaseState, precondition.ExpectedOwner, precondition.ExpectedLeaseGeneration, precondition.ExpectedWorkRevision,
			precondition.ProjectConcurrencyLimit, run.ProjectID, precondition.ProjectConcurrencyLimit)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return nil
		}
		if _, err := tx.Exec(`INSERT INTO run_authorizations(project_id, record_id, lease_generation, attempt_id, source, actor, trigger, project_automation_enabled, created_at) VALUES(?,?,?,?,?,?,?,?,?)`, auth.ProjectID, auth.RecordID, auth.LeaseGeneration, attempt.AttemptID, auth.Source, auth.Actor, auth.Trigger, boolToInt(auth.ProjectAutomationEnabled), auth.CreatedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO attempts(attempt_id, project_id, record_id, item_id, runner, lane, worker_policy_fingerprint, work_revision, workspace_path, parent_attempt_id, branch_name, provider_idempotency_key, outcome, started_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, attempt.AttemptID, attempt.ProjectID, attempt.RecordID, attempt.ItemID, attempt.Runner, attempt.Lane, attempt.WorkerPolicyFP, attempt.WorkRevision, attempt.WorkspacePath, attempt.ParentAttemptID, attempt.BranchName, attempt.ProviderIdempotencyKey, attempt.Outcome, attempt.StartedAt); err != nil {
			return err
		}
		if err := insertManagedAttemptExecutionTx(tx, attempt, generation); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimed, err
}

// claimRunLeaseWithDirectiveAttempt is the directed-dispatch commit boundary.
// A one-shot authorization must never be consumed unless the matching lease,
// authorization trail, and durable attempt intent all exist. Keeping those
// writes in one SQLite transaction lets normal stale-lease recovery handle a
// crash after the claim without losing the operator's exactly-once request.
func (s *RuntimeStore) claimRunLeaseWithDirectiveAttempt(run RunStatus, owner string, generation int, ttl time.Duration, now time.Time, precondition RuntimeLeaseClaimPrecondition, auth RunAuthorization, attempt RunAttempt) (bool, error) {
	if strings.TrimSpace(run.ProjectID) == "" || strings.TrimSpace(run.RecordID) == "" || strings.TrimSpace(owner) == "" || generation <= 0 {
		return false, tuskerError(errorInvalidArg, "directed lease claim requires project, task, owner, and generation")
	}
	if strings.TrimSpace(attempt.AttemptID) == "" || attempt.AttemptID != owner {
		return false, tuskerError(errorInvalidArg, "directed lease claim requires an attempt matching the lease owner")
	}
	expectedLeaseState := strings.TrimSpace(string(precondition.ExpectedLeaseState))
	if expectedLeaseState == "" {
		return false, tuskerError(errorInvalidArg, "directed lease claim requires expected lease state")
	}
	if ttl <= 0 {
		ttl = defaultRunLeaseTTL
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	createdAt := now.Format(time.RFC3339Nano)
	auth.ProjectID, auth.RecordID, auth.LeaseGeneration = run.ProjectID, run.RecordID, generation
	auth.Actor = firstNonEmpty(strings.TrimSpace(auth.Actor), owner)
	auth.Source = firstNonEmpty(strings.TrimSpace(auth.Source), "human_run_directive")
	auth.CreatedAt = createdAt
	attempt.ProjectID, attempt.RecordID = run.ProjectID, run.RecordID
	attempt.AttemptID = owner
	attempt.ItemID = firstNonEmpty(attempt.ItemID, run.ItemID)
	attempt.Runner = firstNonEmpty(attempt.Runner, run.Runner)
	attempt.Lane = firstNonEmpty(attempt.Lane, run.Lane, runLaneExecute)
	attempt.WorkRevision = run.WorkRevision
	attempt.Outcome = firstNonEmpty(attempt.Outcome, string(AttemptOutcomeNone))
	attempt.StartedAt = firstNonEmpty(attempt.StartedAt, createdAt)

	claimed := false
	err := s.withBusyRetry(func() error {
		claimed = false
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if attempt.ProviderIdempotencyKey != "" && attempt.ExternalThreadCap > 0 {
			count, err := externalThreadReservationCountTx(tx, run.ProjectID, run.RecordID)
			if err != nil {
				return err
			}
			if count >= attempt.ExternalThreadCap {
				return nil
			}
		}
		var scopeJSON string
		scopeKey := waveExecutionScopeKey(run.ProjectID, auth.DirectiveWaveID)
		scopeErr := tx.QueryRow(`SELECT value FROM daemon_settings WHERE key = ?`, scopeKey).Scan(&scopeJSON)
		var scope waveExecutionScope
		if scopeErr == nil {
			if err := json.Unmarshal([]byte(scopeJSON), &scope); err != nil {
				return err
			}
			expiresAt, err := time.Parse(time.RFC3339Nano, scope.ExpiresAt)
			if err != nil {
				return err
			}
			if !expiresAt.After(now) {
				keepPolling, err := hasActiveWavePollingScopeTx(tx, run.ProjectID, scopeKey, now)
				if err != nil {
					return err
				}
				if scope.EnabledProjectPolling && !keepPolling {
					if _, err := tx.Exec(`UPDATE projects SET enabled = 0, health = ?, last_error = '' WHERE project_id = ?`, string(projectHealthDisabled), run.ProjectID); err != nil {
						return err
					}
				}
				if _, err := tx.Exec(`DELETE FROM daemon_settings WHERE key = ?`, scopeKey); err != nil {
					return err
				}
				return tx.Commit()
			}
			if scope.WaveID != auth.DirectiveWaveID || scope.AuthorizationFingerprint != auth.DirectiveAuthorizationFingerprint || scope.WaveAuthorizedAt != auth.DirectiveWaveAuthorizedAt {
				return nil
			}
		} else if !errors.Is(scopeErr, sql.ErrNoRows) {
			return scopeErr
		} else if auth.DirectiveWaveID != "" || auth.DirectiveAuthorizationFingerprint != "" || auth.DirectiveWaveAuthorizedAt != "" {
			return nil
		}
		directiveResult, err := tx.Exec(`UPDATE run_directives SET state = 'consumed', reason = ''
			WHERE project_id = ? AND record_id = ? AND state = 'queued' AND julianday(expires_at) > julianday(?)
				AND wave_id = ? AND authorization_fingerprint = ? AND wave_authorized_at = ?`,
			run.ProjectID, run.RecordID, createdAt, auth.DirectiveWaveID, auth.DirectiveAuthorizationFingerprint, auth.DirectiveWaveAuthorizedAt)
		if err != nil {
			return err
		}
		directiveRows, err := directiveResult.RowsAffected()
		if err != nil {
			return err
		}
		if directiveRows == 0 {
			return nil
		}

		claimResult, err := tx.Exec(`UPDATE runs
			SET lease_state = 'claimed', lease_owner = ?, lease_generation = ?, lease_expires_at = ?, lease_host = ?,
				last_heartbeat_at = ?, updated_at = ?, hand_run = 0, attempt_count = ?, active_attempt_id = ?,
				runner = ?, runner_profile = ?, runner_harness = ?, runner_model = ?, runner_effort = ?,
				worker_policy_fingerprint = ?, execute_policy_fingerprint = ?, lane = ?,
				started_at = CASE WHEN started_at = '' THEN ? ELSE started_at END, last_event_at = ?
			WHERE project_id = ? AND record_id = ?
				AND (
					NOT EXISTS (SELECT 1 FROM projects project WHERE project.project_id = runs.project_id)
					OR EXISTS (SELECT 1 FROM projects project WHERE project.project_id = runs.project_id AND project.enabled = 1)
				)
				AND lease_state NOT IN ('claimed', 'running') AND lease_state = ? AND lease_owner = ?
				AND lease_generation = ? AND work_revision = ?
				AND (? <= 0 OR (SELECT COUNT(1) FROM runs active WHERE active.project_id = ? AND active.lease_state IN ('claimed','running')) < ?)`,
			owner, generation, now.Add(ttl).Format(time.RFC3339Nano), runtimeLeaseHost(), createdAt, createdAt,
			run.AttemptCount+1, owner, attempt.Runner, run.RunnerProfile, run.RunnerHarness, run.RunnerModel, run.RunnerEffort,
			attempt.WorkerPolicyFP, run.ExecutePolicyFP, attempt.Lane, attempt.StartedAt, createdAt,
			run.ProjectID, run.RecordID, expectedLeaseState, precondition.ExpectedOwner,
			precondition.ExpectedLeaseGeneration, precondition.ExpectedWorkRevision,
			precondition.ProjectConcurrencyLimit, run.ProjectID, precondition.ProjectConcurrencyLimit)
		if err != nil {
			return err
		}
		claimRows, err := claimResult.RowsAffected()
		if err != nil {
			return err
		}
		if claimRows == 0 {
			return nil
		}
		if _, err := tx.Exec(`INSERT INTO run_authorizations(project_id, record_id, lease_generation, attempt_id, source, actor, trigger, project_automation_enabled, created_at)
			VALUES(?,?,?,?,?,?,?,?,?)`, auth.ProjectID, auth.RecordID, auth.LeaseGeneration, attempt.AttemptID, auth.Source, auth.Actor, auth.Trigger, boolToInt(auth.ProjectAutomationEnabled), auth.CreatedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO attempts(attempt_id, project_id, record_id, item_id, runner, lane, worker_policy_fingerprint, work_revision, workspace_path, parent_attempt_id, branch_name, provider_idempotency_key, outcome, started_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, attempt.AttemptID, attempt.ProjectID, attempt.RecordID, attempt.ItemID, attempt.Runner, attempt.Lane, attempt.WorkerPolicyFP, attempt.WorkRevision, attempt.WorkspacePath, attempt.ParentAttemptID, attempt.BranchName, attempt.ProviderIdempotencyKey, attempt.Outcome, attempt.StartedAt); err != nil {
			return err
		}
		if err := insertManagedAttemptExecutionTx(tx, attempt, generation); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimed, err
}

// claimRunLeaseWithWorkSessionAttempt is the interactive counterpart to the
// directive claim transaction.  It intentionally does not read or consume a
// directive: a user-directed session authorizes exactly this lease and no
// daemon work.  Lease, authorization, and attempt intent either commit
// together or do not exist at all.
func (s *RuntimeStore) claimRunLeaseWithWorkSessionAttempt(run RunStatus, owner string, generation int, ttl time.Duration, now time.Time, precondition RuntimeLeaseClaimPrecondition, auth RunAuthorization, attempt RunAttempt, identity RunIdentityMetadata) (bool, error) {
	if strings.TrimSpace(run.ProjectID) == "" || strings.TrimSpace(run.RecordID) == "" || strings.TrimSpace(owner) == "" || generation <= 0 || strings.TrimSpace(attempt.AttemptID) == "" {
		return false, tuskerError(errorInvalidArg, "work-session claim requires project, task, owner, generation, and attempt")
	}
	if identity.ProjectID != run.ProjectID || identity.RecordID != run.RecordID || identity.RepoRoot == "" || identity.WorkspacePath == "" || identity.WorkspaceMode == "" || identity.Runner == "" {
		return false, tuskerError(errorInvalidArg, "work-session claim requires an exact repository, workspace, branch, and source identity")
	}
	expectedLeaseState := strings.TrimSpace(string(precondition.ExpectedLeaseState))
	if expectedLeaseState == "" {
		return false, tuskerError(errorInvalidArg, "work-session claim requires expected lease state")
	}
	if ttl <= 0 {
		ttl = defaultRunLeaseTTL
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	createdAt := now.Format(time.RFC3339Nano)
	auth.ProjectID, auth.RecordID, auth.LeaseGeneration = run.ProjectID, run.RecordID, generation
	auth.Actor, auth.Source, auth.CreatedAt = firstNonEmpty(strings.TrimSpace(auth.Actor), owner), firstNonEmpty(strings.TrimSpace(auth.Source), "tusker_cli"), createdAt
	attempt.ProjectID, attempt.RecordID = run.ProjectID, run.RecordID
	attempt.ItemID = firstNonEmpty(attempt.ItemID, run.ItemID)
	attempt.Runner, attempt.Lane = firstNonEmpty(attempt.Runner, run.Runner), firstNonEmpty(attempt.Lane, run.Lane, runLaneExecute)
	attempt.WorkspacePath = identity.WorkspacePath
	attempt.WorkRevision, attempt.Outcome, attempt.StartedAt = run.WorkRevision, firstNonEmpty(attempt.Outcome, string(AttemptOutcomeNone)), firstNonEmpty(attempt.StartedAt, createdAt)
	identity.CreatedAt = firstNonEmpty(identity.CreatedAt, createdAt)
	claimed := false
	err := s.withBusyRetry(func() error {
		claimed = false
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		claimResult, err := tx.Exec(`UPDATE runs
			SET lease_state = 'claimed', lease_owner = ?, lease_generation = ?, lease_expires_at = ?, lease_host = ?,
				last_heartbeat_at = ?, updated_at = ?, hand_run = 1, attempt_count = ?, active_attempt_id = ?,
				runner = ?, lane = ?, workspace_path = ?, started_at = CASE WHEN started_at = '' THEN ? ELSE started_at END, last_event_at = ?
			WHERE project_id = ? AND record_id = ?
				AND lease_state NOT IN ('claimed', 'running') AND lease_state = ? AND lease_owner = ?
				AND lease_generation = ? AND work_revision = ?
				AND (? <= 0 OR (SELECT COUNT(1) FROM runs active WHERE active.project_id = ? AND active.lease_state IN ('claimed','running')) < ?)`,
			owner, generation, now.Add(ttl).Format(time.RFC3339Nano), runtimeLeaseHost(), createdAt, createdAt,
			run.AttemptCount+1, attempt.AttemptID, attempt.Runner, attempt.Lane, identity.WorkspacePath, attempt.StartedAt, createdAt,
			run.ProjectID, run.RecordID, expectedLeaseState, precondition.ExpectedOwner, precondition.ExpectedLeaseGeneration, precondition.ExpectedWorkRevision,
			precondition.ProjectConcurrencyLimit, run.ProjectID, precondition.ProjectConcurrencyLimit)
		if err != nil {
			return err
		}
		rows, err := claimResult.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return nil
		}
		if _, err := tx.Exec(`INSERT INTO run_authorizations(project_id, record_id, lease_generation, attempt_id, source, actor, trigger, project_automation_enabled, created_at) VALUES(?,?,?,?,?,?,?,?,?)`, auth.ProjectID, auth.RecordID, auth.LeaseGeneration, attempt.AttemptID, auth.Source, auth.Actor, auth.Trigger, boolToInt(auth.ProjectAutomationEnabled), auth.CreatedAt); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO attempts(attempt_id, project_id, record_id, item_id, runner, lane, worker_policy_fingerprint, work_revision, workspace_path, parent_attempt_id, branch_name, outcome, started_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, attempt.AttemptID, attempt.ProjectID, attempt.RecordID, attempt.ItemID, attempt.Runner, attempt.Lane, attempt.WorkerPolicyFP, attempt.WorkRevision, attempt.WorkspacePath, attempt.ParentAttemptID, attempt.BranchName, attempt.Outcome, attempt.StartedAt); err != nil {
			return err
		}
		if err := insertWorkSessionExecutionTx(tx, attempt); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO run_identity_metadata(project_id,record_id,repo_root,workspace_path,workspace_mode,runner,branch,head,created_at)
			VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(project_id,record_id) DO UPDATE SET repo_root=excluded.repo_root, workspace_path=excluded.workspace_path, workspace_mode=excluded.workspace_mode, runner=excluded.runner, branch=excluded.branch, head=excluded.head`,
			identity.ProjectID, identity.RecordID, identity.RepoRoot, identity.WorkspacePath, identity.WorkspaceMode, identity.Runner, identity.Branch, identity.Head, identity.CreatedAt); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	return claimed, err
}

func (s *RuntimeStore) RunLeaseMatches(projectID, recordID, owner string, generation int) (bool, error) {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(recordID) == "" || strings.TrimSpace(owner) == "" || generation <= 0 {
		return false, nil
	}
	var count int
	if err := s.queryRowScan(`SELECT COUNT(1) FROM runs WHERE project_id = ? AND record_id = ? AND lease_owner = ? AND lease_generation = ?`, []any{projectID, recordID, owner, generation}, &count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func (s *RuntimeStore) SaveAttemptIfRunLease(attempt RunAttempt, owner string, generation int) (bool, error) {
	matched, err := s.RunLeaseMatches(attempt.ProjectID, attempt.RecordID, owner, generation)
	if err != nil || !matched {
		return false, err
	}
	if err := s.SaveAttempt(attempt); err != nil {
		return false, err
	}
	return s.RunLeaseMatches(attempt.ProjectID, attempt.RecordID, owner, generation)
}

func (s *RuntimeStore) UpdateRunIfLease(run RunStatus, owner string, generation int) (bool, error) {
	if strings.TrimSpace(run.ProjectID) == "" || strings.TrimSpace(run.RecordID) == "" {
		return false, tuskerError(errorInvalidArg, "conditional run update requires project_id and record_id")
	}
	if strings.TrimSpace(owner) == "" || generation <= 0 {
		return false, tuskerError(errorInvalidArg, "conditional run update requires lease owner and generation")
	}
	if run.LeaseState == "" {
		run.LeaseState = string(LeaseStateUnclaimed)
	}
	if run.AttemptOutcome == "" {
		run.AttemptOutcome = string(AttemptOutcomeNone)
	}
	if strings.TrimSpace(run.UpdatedAt) == "" {
		run.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	result, err := s.exec(`UPDATE runs SET
		item_id = ?,
		runner = ?,
		runner_profile = ?,
		runner_harness = ?,
		runner_model = ?,
		runner_effort = ?,
		worker_policy_fingerprint = ?,
		execute_policy_fingerprint = ?,
		lane = ?,
		lease_state = ?,
		lease_owner = ?,
		lease_generation = ?,
		lease_expires_at = ?,
		lease_host = ?,
		attempt_outcome = ?,
		active_attempt_id = ?,
		workspace_path = ?,
		session_ref = ?,
		cloud_task_id = ?,
		cloud_status = ?,
		cloud_environment_id = ?,
		cloud_attempt_number = ?,
		pull_request_url = ?,
		apply_ref = ?,
		logs_summary = ?,
		final_summary = ?,
		process_pid = ?,
		process_pgid = ?,
		process_started_at = ?,
		prompt_path = ?,
		event_sink_path = ?,
		raw_log_path = ?,
		status_path = ?,
		work_revision = ?,
		attempt_count = ?,
		next_retry_at = ?,
		last_error = ?,
		last_event_at = ?,
		first_event_at = ?,
		last_heartbeat_at = ?,
		terminal = ?,
		started_at = ?,
		updated_at = ?
		WHERE project_id = ? AND record_id = ? AND lease_owner = ? AND lease_generation = ?`,
		run.ItemID, run.Runner, run.RunnerProfile, run.RunnerHarness, run.RunnerModel, run.RunnerEffort, run.WorkerPolicyFP, run.ExecutePolicyFP, run.Lane, run.LeaseState, run.LeaseOwner, run.LeaseGeneration, run.LeaseExpiresAt, run.LeaseHost, run.AttemptOutcome, run.ActiveAttemptID, run.WorkspacePath, run.SessionRef, run.CloudTaskID, run.CloudStatus, run.CloudEnvironmentID, run.CloudAttemptNumber, run.PullRequestURL, run.ApplyRef, run.LogsSummary, run.FinalSummary, run.ProcessPID, run.ProcessPGID, run.ProcessStartedAt, run.PromptPath, run.EventSinkPath, run.RawLogPath, run.StatusPath, run.WorkRevision, run.AttemptCount, run.NextRetryAt, run.LastError, run.LastEventAt, run.FirstEventAt, run.LastHeartbeatAt, boolToInt(run.Terminal), run.StartedAt, run.UpdatedAt, run.ProjectID, run.RecordID, owner, generation)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 && !runConsumesDispatchCapacity(run) {
		if err := s.releaseInactiveTaskResourceLeases(run.ProjectID, run.RecordID, "run completion released dispatch capacity", time.Now().UTC()); err != nil {
			return false, err
		}
	}
	return affected > 0, nil
}

func (s *RuntimeStore) InterruptRunIfSnapshot(expected, interrupted RunStatus) (bool, error) {
	if strings.TrimSpace(expected.ProjectID) == "" || strings.TrimSpace(expected.RecordID) == "" {
		return false, tuskerError(errorInvalidArg, "conditional interrupt requires project_id and record_id")
	}
	result, err := s.exec(`UPDATE runs SET
		lease_state = ?,
		lease_owner = ?,
		lease_expires_at = ?,
		attempt_outcome = ?,
		active_attempt_id = ?,
		process_pid = ?,
		process_pgid = ?,
		process_started_at = ?,
		prompt_path = ?,
		event_sink_path = ?,
		raw_log_path = ?,
		status_path = ?,
		next_retry_at = ?,
		last_error = ?,
		terminal = ?,
		updated_at = ?
		WHERE project_id = ? AND record_id = ?
			AND lease_state = ?
			AND lease_owner = ?
			AND lease_generation = ?
			AND active_attempt_id = ?
			AND work_revision = ?
			AND process_pid = ?
			AND process_pgid = ?
			AND process_started_at = ?`,
		interrupted.LeaseState, interrupted.LeaseOwner, interrupted.LeaseExpiresAt,
		interrupted.AttemptOutcome, interrupted.ActiveAttemptID,
		interrupted.ProcessPID, interrupted.ProcessPGID, interrupted.ProcessStartedAt,
		interrupted.PromptPath, interrupted.EventSinkPath, interrupted.RawLogPath, interrupted.StatusPath,
		interrupted.NextRetryAt, interrupted.LastError, boolToInt(interrupted.Terminal), interrupted.UpdatedAt,
		expected.ProjectID, expected.RecordID,
		expected.LeaseState, expected.LeaseOwner, expected.LeaseGeneration,
		expected.ActiveAttemptID, expected.WorkRevision,
		expected.ProcessPID, expected.ProcessPGID, expected.ProcessStartedAt)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 && !runConsumesDispatchCapacity(interrupted) {
		if err := s.releaseInactiveTaskResourceLeases(interrupted.ProjectID, interrupted.RecordID, "run interruption released dispatch capacity", time.Now().UTC()); err != nil {
			return false, err
		}
	}
	return affected > 0, nil
}

func (s *RuntimeStore) RenewRunLease(input RuntimeLeaseRenewal) (bool, error) {
	if strings.TrimSpace(input.ProjectID) == "" || strings.TrimSpace(input.RecordID) == "" {
		return false, tuskerError(errorInvalidArg, "lease renewal requires project_id and record_id")
	}
	if strings.TrimSpace(input.Owner) == "" {
		return false, tuskerError(errorInvalidArg, "lease renewal requires owner")
	}
	if input.Generation <= 0 {
		return false, tuskerError(errorInvalidArg, "lease renewal requires generation")
	}
	if !input.Dispatchable {
		return false, nil
	}
	now := input.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ttl := input.TTL
	if ttl <= 0 {
		ttl = defaultRunLeaseTTL
	}
	host := runtimeLeaseHost()
	result, err := s.exec(`UPDATE runs
		SET lease_state = CASE WHEN lease_state = 'claimed' THEN 'running' ELSE lease_state END,
			lease_expires_at = ?,
			lease_host = ?,
			last_heartbeat_at = ?,
			process_pid = CASE WHEN ? > 0 THEN ? ELSE process_pid END,
			process_pgid = CASE WHEN ? > 0 THEN ? ELSE process_pgid END,
			process_started_at = CASE WHEN ? != '' THEN ? ELSE process_started_at END,
			updated_at = ?
		WHERE project_id = ? AND record_id = ?
			AND lease_owner = ? AND lease_generation = ?
			AND lease_state IN ('claimed', 'running')`,
		now.Add(ttl).Format(time.RFC3339), host, now.Format(time.RFC3339),
		input.ProcessPID, input.ProcessPID, input.ProcessPGID, input.ProcessPGID, input.ProcessStarted, input.ProcessStarted, now.Format(time.RFC3339),
		input.ProjectID, input.RecordID, input.Owner, input.Generation)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func (s *RuntimeStore) ReclaimExpiredRunLease(projectID, recordID string, now time.Time, ttl time.Duration, reason string) (bool, error) {
	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(recordID) == "" {
		return false, tuskerError(errorInvalidArg, "lease reclaim requires project_id and record_id")
	}
	current, err := s.FindRunScoped(projectID, recordID)
	if err != nil {
		return false, err
	}
	if current == nil {
		return false, nil
	}
	return s.reclaimExpiredRunLeaseIfSnapshot(*current, now, ttl, reason)
}

// ReclaimExpiredRunLeaseIfSnapshot is the operator-facing reclaim primitive.
// Its immutable lease/process snapshot makes a late manual reclaim a safe
// no-op instead of clearing a replacement attempt's ownership.
func (s *RuntimeStore) ReclaimExpiredRunLeaseIfSnapshot(expected RunStatus, now time.Time, ttl time.Duration, reason string) (bool, error) {
	if strings.TrimSpace(expected.ProjectID) == "" || strings.TrimSpace(expected.RecordID) == "" || strings.TrimSpace(expected.LeaseOwner) == "" || expected.LeaseGeneration <= 0 || strings.TrimSpace(expected.ActiveAttemptID) == "" || expected.ProcessPID <= 0 || expected.ProcessPGID <= 0 || strings.TrimSpace(expected.ProcessStartedAt) == "" {
		return false, tuskerError(errorInvalidArg, "manual lease reclaim requires exact owner, generation, attempt, and process identity")
	}
	return s.reclaimExpiredRunLeaseIfSnapshot(expected, now, ttl, reason)
}

func (s *RuntimeStore) reclaimExpiredRunLeaseIfSnapshot(expected RunStatus, now time.Time, ttl time.Duration, reason string) (bool, error) {
	// Interactive sessions get a full day of quiet grace and retain the fence
	// whenever their process identity is alive or uncertain.
	if expected.HandRun && !expected.Terminal && !quietInteractiveLeaseExpired(expected, now) {
		return false, nil
	}
	if ttl <= 0 {
		ttl = defaultRunLeaseTTL
	}
	now = now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cutoff := now.Add(-2 * ttl).Format(time.RFC3339)
	if strings.TrimSpace(reason) == "" {
		reason = "lease expired past reclaim grace"
	}
	// A stale heartbeat does not prove process death. Any live PID or process
	// group is enough to refuse reclaim; a start-time probe failure is also not
	// a licence to orphan the holder. The manual form additionally rejects an
	// absent identity above, so it cannot convert uncertainty into dispatch
	// capacity.
	if expected.ProcessPID > 0 && runProcessGroupAlive(expected) {
		return false, nil
	}
	result, err := s.exec(`UPDATE runs
		SET lease_state = CASE WHEN hand_run = 1 THEN 'released' ELSE 'interrupted' END,
			attempt_outcome = CASE WHEN hand_run = 1 THEN 'abandoned' ELSE 'interrupted' END,
			next_retry_at = '',
			last_error = ?,
			process_pid = 0,
			process_pgid = 0,
			process_started_at = '',
			lease_owner = '',
			lease_expires_at = '',
			updated_at = ?
		WHERE project_id = ? AND record_id = ?
			AND (hand_run IS NULL OR hand_run = 0 OR lease_expires_at < ?)
			AND lease_state IN ('claimed', 'running')
			AND lease_expires_at != ''
			AND lease_expires_at < ?
			AND lease_owner = ?
			AND lease_generation = ?
			AND active_attempt_id = ?
			AND work_revision = ?
			AND process_pid = ?
			AND process_pgid = ?
			AND process_started_at = ?`,
		reason, now.Format(time.RFC3339), expected.ProjectID, expected.RecordID, now.Add(-quietInteractiveLeaseTTL).Format(time.RFC3339), cutoff,
		expected.LeaseOwner, expected.LeaseGeneration, expected.ActiveAttemptID, expected.WorkRevision,
		expected.ProcessPID, expected.ProcessPGID, expected.ProcessStartedAt)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 {
		if err := s.releaseInactiveTaskResourceLeases(expected.ProjectID, expected.RecordID, "expired run reclaim released dispatch capacity", now); err != nil {
			return false, err
		}
	}
	return affected > 0, nil
}

func (s *RuntimeStore) CheckRunLeaseGeneration(projectID, recordID string, generation int) error {
	if generation <= 0 {
		return nil
	}
	var current int
	err := s.queryRowScan(`SELECT lease_generation FROM runs WHERE project_id = ? AND record_id = ?`, []any{projectID, recordID}, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return tuskerError(errorNotFound, "run not found: "+recordID)
	}
	if err != nil {
		return err
	}
	if current != generation {
		return tuskerError(errorInvalidTransition, fmt.Sprintf("stale lease generation: got %d, current %d", generation, current))
	}
	return nil
}

func (s *RuntimeStore) SaveAttempt(attempt RunAttempt) error {
	return saveAttempt(s.db, attempt)
}

type runtimeAttemptExecutor interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func saveAttempt(executor runtimeAttemptExecutor, attempt RunAttempt) error {
	if attempt.ReasonCode != "" {
		if _, ok := runFailureReason(RunFailureReasonCode(attempt.ReasonCode)); !ok {
			return tuskerError(errorInvalidArg, "unknown run failure reason code: "+attempt.ReasonCode)
		}
	}
	if attempt.EndStateJSON == "" && attempt.EndState.Schema != "" {
		if encoded, err := json.Marshal(attempt.EndState); err == nil {
			attempt.EndStateJSON = string(encoded)
		}
	}
	_, err := executor.Exec(`INSERT INTO attempts (
		attempt_id, project_id, record_id, item_id, runner, lane, worker_policy_fingerprint, work_revision, workspace_path, session_ref, parent_attempt_id, child_type, branch_name, merge_rule, fanout_group, cloud_task_id, provider_idempotency_key, cloud_status, cloud_environment_id, cloud_attempt_number, pull_request_url, apply_ref, logs_summary, final_summary, end_state_json, process_pid, outcome, exit_code, turns_used, prompt_path, event_sink_path, raw_log_path, status_path, last_error, reason_code, started_at, finished_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(attempt_id) DO UPDATE SET
		project_id=CASE WHEN attempts.project_id != '' THEN attempts.project_id ELSE excluded.project_id END,
		record_id=CASE WHEN attempts.record_id != '' THEN attempts.record_id ELSE excluded.record_id END,
		item_id=CASE WHEN attempts.item_id != '' THEN attempts.item_id ELSE excluded.item_id END,
		runner=CASE WHEN attempts.runner != '' THEN attempts.runner ELSE excluded.runner END,
		lane=excluded.lane,
		worker_policy_fingerprint=excluded.worker_policy_fingerprint,
		work_revision=excluded.work_revision,
		workspace_path=excluded.workspace_path,
		session_ref=CASE WHEN excluded.session_ref != '' THEN excluded.session_ref ELSE attempts.session_ref END,
		parent_attempt_id=CASE WHEN attempts.parent_attempt_id != '' THEN attempts.parent_attempt_id ELSE excluded.parent_attempt_id END,
		child_type=CASE WHEN attempts.child_type != '' THEN attempts.child_type ELSE excluded.child_type END,
		branch_name=excluded.branch_name,
		merge_rule=excluded.merge_rule,
		fanout_group=excluded.fanout_group,
		cloud_task_id=excluded.cloud_task_id,
		provider_idempotency_key=CASE WHEN attempts.provider_idempotency_key != '' THEN attempts.provider_idempotency_key ELSE excluded.provider_idempotency_key END,
		cloud_status=excluded.cloud_status,
		cloud_environment_id=excluded.cloud_environment_id,
		cloud_attempt_number=excluded.cloud_attempt_number,
		pull_request_url=excluded.pull_request_url,
		apply_ref=CASE WHEN excluded.apply_ref != '' THEN excluded.apply_ref ELSE attempts.apply_ref END,
		logs_summary=CASE WHEN excluded.logs_summary != '' THEN excluded.logs_summary ELSE attempts.logs_summary END,
		final_summary=CASE WHEN excluded.final_summary != '' THEN excluded.final_summary ELSE attempts.final_summary END,
		end_state_json=CASE WHEN excluded.end_state_json != '' THEN excluded.end_state_json ELSE attempts.end_state_json END,
		process_pid=excluded.process_pid,
		outcome=excluded.outcome,
		exit_code=excluded.exit_code,
		turns_used=excluded.turns_used,
		prompt_path=excluded.prompt_path,
		event_sink_path=excluded.event_sink_path,
		raw_log_path=excluded.raw_log_path,
		status_path=excluded.status_path,
		last_error=excluded.last_error,
		reason_code=excluded.reason_code,
		started_at=CASE WHEN attempts.started_at != '' THEN attempts.started_at ELSE excluded.started_at END,
		finished_at=excluded.finished_at`,
		attempt.AttemptID, attempt.ProjectID, attempt.RecordID, attempt.ItemID, attempt.Runner, attempt.Lane, attempt.WorkerPolicyFP, attempt.WorkRevision, attempt.WorkspacePath, attempt.SessionRef, attempt.ParentAttemptID, attempt.ChildType, attempt.BranchName, attempt.MergeRule, attempt.FanoutGroup, attempt.CloudTaskID, attempt.ProviderIdempotencyKey, attempt.CloudStatus, attempt.CloudEnvironmentID, attempt.CloudAttemptNumber, attempt.PullRequestURL, attempt.ApplyRef, attempt.LogsSummary, attempt.FinalSummary, attempt.EndStateJSON, attempt.ProcessPID, attempt.Outcome, attempt.ExitCode, attempt.TurnsUsed, attempt.PromptPath, attempt.EventSinkPath, attempt.RawLogPath, attempt.StatusPath, attempt.LastError, attempt.ReasonCode, attempt.StartedAt, attempt.FinishedAt)
	return err
}

// FinalizeRunLease atomically records the terminal attempt and retires its
// live lease.  The same owner/generation/revision predicate fences a former
// owner after reclaim or takeover: on a miss neither row is changed.
func (s *RuntimeStore) FinalizeRunLease(run RunStatus, attempt RunAttempt, owner string, generation int) (bool, error) {
	if strings.TrimSpace(run.ProjectID) == "" || strings.TrimSpace(run.RecordID) == "" || strings.TrimSpace(owner) == "" || generation <= 0 {
		return false, tuskerError(errorInvalidArg, "terminal run handoff requires project, task, owner, and lease generation")
	}
	claimed := false
	err := s.withBusyRetry(func() error {
		claimed = false
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		result, err := tx.Exec(`UPDATE runs SET
			lease_state = ?, lease_owner = ?, lease_expires_at = ?, attempt_outcome = ?, active_attempt_id = ?,
			logs_summary = ?, final_summary = ?, process_pid = ?, process_pgid = ?, process_started_at = ?,
			last_error = ?, last_event_at = ?, updated_at = ?
			WHERE project_id = ? AND record_id = ? AND lease_state IN ('claimed', 'running')
				AND lease_owner = ? AND lease_generation = ? AND work_revision = ?`,
			run.LeaseState, run.LeaseOwner, run.LeaseExpiresAt, run.AttemptOutcome, run.ActiveAttemptID,
			run.LogsSummary, run.FinalSummary, run.ProcessPID, run.ProcessPGID, run.ProcessStartedAt,
			run.LastError, run.LastEventAt, run.UpdatedAt,
			run.ProjectID, run.RecordID, owner, generation, run.WorkRevision)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			return nil
		}
		if err := saveAttempt(tx, attempt); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		claimed = true
		return nil
	})
	if err != nil || !claimed {
		return claimed, err
	}
	if err := s.releaseInactiveTaskResourceLeases(run.ProjectID, run.RecordID, "run completion released dispatch capacity", time.Now().UTC()); err != nil {
		return false, err
	}
	return true, nil
}

const tokenUsageObserved = "observed"
const tokenUsageDerived = "derived"

// Positive legacy counters were captured; zero defaults do not establish presence.
func normalizeTokenUsageSource(value int, source string) string {
	if value < 0 {
		return ""
	}
	if source == tokenUsageObserved || source == tokenUsageDerived {
		return source
	}
	if source == "" && value > 0 {
		return tokenUsageObserved
	}
	return ""
}
func normalizeRunTurnUsageSources(turn *RunTurn) {
	turn.InputTokensSource = normalizeTokenUsageSource(turn.InputTokens, turn.InputTokensSource)
	turn.OutputTokensSource = normalizeTokenUsageSource(turn.OutputTokens, turn.OutputTokensSource)
	turn.TotalTokensSource = normalizeTokenUsageSource(turn.TotalTokens, turn.TotalTokensSource)
}
func mergeTokenUsageCounter(current int, currentSource string, incoming int, incomingSource string) (int, string) {
	currentSource = normalizeTokenUsageSource(current, currentSource)
	incomingSource = normalizeTokenUsageSource(incoming, incomingSource)
	if incomingSource != "" && (incoming > current || incoming == current && (currentSource != tokenUsageObserved || incomingSource == tokenUsageObserved)) {
		return incoming, incomingSource
	}
	return current, currentSource
}

// A historical store may be measured before its writer next opens it. Missing
// presence columns are read as unknown; this path never performs a migration.
func (s *RuntimeStore) turnUsageSourceColumns() (string, error) {
	rows, err := s.query(`PRAGMA table_info(turns)`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	present := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, kind string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
			return "", err
		}
		present[name] = true
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	cols := []string{}
	for _, name := range []string{"input_tokens_source", "output_tokens_source", "total_tokens_source"} {
		if present[name] {
			cols = append(cols, name)
		} else {
			cols = append(cols, "'' AS "+name)
		}
	}
	return strings.Join(cols, ", "), nil
}

func (s *RuntimeStore) SaveTurn(turn RunTurn) error {
	if strings.TrimSpace(turn.TurnID) == "" {
		return tuskerError(errorInvalidArg, "turn_id is required")
	}
	if strings.TrimSpace(turn.AttemptID) == "" {
		return tuskerError(errorInvalidArg, "attempt_id is required")
	}
	if turn.LeaseGeneration > 0 {
		if err := s.CheckRunLeaseGeneration(turn.ProjectID, turn.RecordID, turn.LeaseGeneration); err != nil {
			return err
		}
	}
	if strings.TrimSpace(turn.LastEventAt) == "" {
		turn.LastEventAt = time.Now().UTC().Format(time.RFC3339)
	}
	turn.InputTokensSource = normalizeTokenUsageSource(turn.InputTokens, turn.InputTokensSource)
	turn.OutputTokensSource = normalizeTokenUsageSource(turn.OutputTokens, turn.OutputTokensSource)
	turn.TotalTokensSource = normalizeTokenUsageSource(turn.TotalTokens, turn.TotalTokensSource)
	if turn.InputTokens < 0 {
		turn.InputTokens = 0
	}
	if turn.OutputTokens < 0 {
		turn.OutputTokens = 0
	}
	if turn.TotalTokens < 0 {
		turn.TotalTokens = 0
	}
	_, err := s.exec(`INSERT INTO turns (
		attempt_id, project_id, record_id, turn_id, turn_index, session_ref, status, input_tokens, output_tokens, total_tokens, input_tokens_source, output_tokens_source, total_tokens_source, started_at, completed_at, last_event_at, last_error
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(attempt_id, turn_id) DO UPDATE SET
		project_id=excluded.project_id,
		record_id=excluded.record_id,
		turn_index=excluded.turn_index,
		session_ref=CASE WHEN excluded.session_ref != '' THEN excluded.session_ref ELSE turns.session_ref END,
		status=CASE
			WHEN turns.status IN ('completed', 'failed', 'interrupted') AND excluded.status = 'running' THEN turns.status
			WHEN excluded.status != '' THEN excluded.status
			ELSE turns.status
		END,
		input_tokens=CASE WHEN excluded.input_tokens_source != '' AND excluded.input_tokens >= turns.input_tokens THEN excluded.input_tokens ELSE turns.input_tokens END,
 input_tokens_source=CASE WHEN excluded.input_tokens_source != '' AND (excluded.input_tokens > turns.input_tokens OR (excluded.input_tokens = turns.input_tokens AND ((turns.input_tokens_source != 'observed' AND NOT (turns.input_tokens_source = '' AND turns.input_tokens > 0)) OR excluded.input_tokens_source = 'observed'))) THEN excluded.input_tokens_source ELSE turns.input_tokens_source END,
		output_tokens=CASE WHEN excluded.output_tokens_source != '' AND excluded.output_tokens >= turns.output_tokens THEN excluded.output_tokens ELSE turns.output_tokens END,
 output_tokens_source=CASE WHEN excluded.output_tokens_source != '' AND (excluded.output_tokens > turns.output_tokens OR (excluded.output_tokens = turns.output_tokens AND ((turns.output_tokens_source != 'observed' AND NOT (turns.output_tokens_source = '' AND turns.output_tokens > 0)) OR excluded.output_tokens_source = 'observed'))) THEN excluded.output_tokens_source ELSE turns.output_tokens_source END,
		total_tokens=CASE WHEN excluded.total_tokens_source != '' AND excluded.total_tokens >= turns.total_tokens THEN excluded.total_tokens ELSE turns.total_tokens END,
 total_tokens_source=CASE WHEN excluded.total_tokens_source != '' AND (excluded.total_tokens > turns.total_tokens OR (excluded.total_tokens = turns.total_tokens AND ((turns.total_tokens_source != 'observed' AND NOT (turns.total_tokens_source = '' AND turns.total_tokens > 0)) OR excluded.total_tokens_source = 'observed'))) THEN excluded.total_tokens_source ELSE turns.total_tokens_source END,
		started_at=CASE WHEN excluded.started_at != '' THEN excluded.started_at ELSE turns.started_at END,
		completed_at=CASE WHEN excluded.completed_at != '' THEN excluded.completed_at ELSE turns.completed_at END,
		last_event_at=CASE
			WHEN turns.status IN ('completed', 'failed', 'interrupted') AND excluded.status = 'running' THEN turns.last_event_at
			WHEN excluded.last_event_at != '' THEN excluded.last_event_at
			ELSE turns.last_event_at
		END,
		last_error=CASE WHEN excluded.last_error != '' THEN excluded.last_error ELSE turns.last_error END`,
		turn.AttemptID, turn.ProjectID, turn.RecordID, turn.TurnID, turn.TurnIndex, turn.SessionRef, turn.Status, turn.InputTokens, turn.OutputTokens, turn.TotalTokens, turn.InputTokensSource, turn.OutputTokensSource, turn.TotalTokensSource, turn.StartedAt, turn.CompletedAt, turn.LastEventAt, turn.LastError)
	return err
}

func (s *RuntimeStore) NextTurnIndex(projectID, recordID, attemptID string) (int, error) {
	var index int
	err := s.queryRowScan(`SELECT COALESCE(MAX(turn_index) + 1, 0)
		FROM turns
		WHERE project_id = ? AND record_id = ? AND attempt_id = ?`, []any{projectID, recordID, attemptID}, &index)
	return index, err
}

func (s *RuntimeStore) ListTurnsForRun(projectID, recordID string) ([]RunTurn, error) {
	return s.listTurnsForRun(projectID, recordID, 0)
}

func (s *RuntimeStore) ListTurnsForRunPage(projectID, recordID string, limit int) ([]RunTurn, bool, error) {
	if limit <= 0 {
		return nil, false, fmt.Errorf("turn page requires a positive limit")
	}
	items, err := s.listTurnsForRun(projectID, recordID, limit+1)
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	return items, truncated, err
}

func (s *RuntimeStore) listTurnsForRun(projectID, recordID string, limit int) ([]RunTurn, error) {
	sources, err := s.turnUsageSourceColumns()
	if err != nil {
		return nil, err
	}
	query := `SELECT attempt_id, project_id, record_id, turn_id, turn_index, session_ref, status, input_tokens, output_tokens, total_tokens, ` + sources + `, started_at, completed_at, last_event_at, last_error
		FROM turns
		WHERE project_id = ? AND record_id = ?
		ORDER BY turn_index ASC, started_at ASC, last_event_at ASC, turn_id ASC`
	args := []any{projectID, recordID}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunTurn
	for rows.Next() {
		var turn RunTurn
		if err := rows.Scan(&turn.AttemptID, &turn.ProjectID, &turn.RecordID, &turn.TurnID, &turn.TurnIndex, &turn.SessionRef, &turn.Status, &turn.InputTokens, &turn.OutputTokens, &turn.TotalTokens, &turn.InputTokensSource, &turn.OutputTokensSource, &turn.TotalTokensSource, &turn.StartedAt, &turn.CompletedAt, &turn.LastEventAt, &turn.LastError); err != nil {
			return nil, err
		}
		normalizeRunTurnUsageSources(&turn)
		out = append(out, turn)
	}
	return out, rows.Err()
}

func (s *RuntimeStore) ListTurnsForAttempt(attemptID string) ([]RunTurn, error) {
	return s.listTurnsForAttempt(attemptID, 0)
}

func (s *RuntimeStore) ListTurnsForAttemptPage(attemptID string, limit int) ([]RunTurn, bool, error) {
	if limit <= 0 {
		return nil, false, fmt.Errorf("turn page requires a positive limit")
	}
	items, err := s.listTurnsForAttempt(attemptID, limit+1)
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	return items, truncated, err
}

func (s *RuntimeStore) listTurnsForAttempt(attemptID string, limit int) ([]RunTurn, error) {
	sources, err := s.turnUsageSourceColumns()
	if err != nil {
		return nil, err
	}
	query := `SELECT attempt_id, project_id, record_id, turn_id, turn_index, session_ref, status, input_tokens, output_tokens, total_tokens, ` + sources + `, started_at, completed_at, last_event_at, last_error
		FROM turns
		WHERE attempt_id = ?
		ORDER BY turn_index ASC, started_at ASC, last_event_at ASC, turn_id ASC`
	args := []any{attemptID}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunTurn
	for rows.Next() {
		var turn RunTurn
		if err := rows.Scan(&turn.AttemptID, &turn.ProjectID, &turn.RecordID, &turn.TurnID, &turn.TurnIndex, &turn.SessionRef, &turn.Status, &turn.InputTokens, &turn.OutputTokens, &turn.TotalTokens, &turn.InputTokensSource, &turn.OutputTokensSource, &turn.TotalTokensSource, &turn.StartedAt, &turn.CompletedAt, &turn.LastEventAt, &turn.LastError); err != nil {
			return nil, err
		}
		normalizeRunTurnUsageSources(&turn)
		out = append(out, turn)
	}
	return out, rows.Err()
}

func (s *RuntimeStore) SaveRuntimeSupervisorDecision(decision RuntimeSupervisorDecision) (RuntimeSupervisorDecision, error) {
	if strings.TrimSpace(decision.ProjectID) == "" {
		return decision, tuskerError(errorInvalidArg, "project_id is required")
	}
	if strings.TrimSpace(decision.RecordID) == "" {
		return decision, tuskerError(errorInvalidArg, "record_id is required")
	}
	if strings.TrimSpace(decision.Kind) == "" {
		return decision, tuskerError(errorInvalidArg, "supervisor decision kind is required")
	}
	if strings.TrimSpace(decision.DecisionID) == "" {
		if strings.TrimSpace(decision.ContextSignal) == "external_loop" {
			decision.DecisionID = deterministicSupervisorDecisionID(decision)
		} else {
			decision.DecisionID = newRecordID()
		}
	}
	if strings.TrimSpace(decision.CreatedAt) == "" {
		decision.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if decision.TargetAttemptID == "" {
		decision.TargetAttemptID = decision.AttemptID
	}
	if decision.AttemptID == "" {
		decision.AttemptID = decision.TargetAttemptID
	}
	if decision.TargetSessionRef == "" {
		decision.TargetSessionRef = decision.SessionRef
	}
	if decision.SessionRef == "" {
		decision.SessionRef = decision.TargetSessionRef
	}
	_, err := s.exec(`INSERT INTO supervisor_decisions (
		decision_id, project_id, record_id, item_id, runner, work_revision, attempt_id, parent_attempt_id, session_ref, parent_session_ref, target_attempt_id, target_session_ref, kind, reason, branch_name, workspace_path, validation_delta, merge_rule, lease_state, context_signal, input_tokens, output_tokens, total_tokens, context_window_tokens, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(decision_id) DO UPDATE SET
		project_id=excluded.project_id,
		record_id=excluded.record_id,
		item_id=excluded.item_id,
		runner=excluded.runner,
		work_revision=excluded.work_revision,
		attempt_id=excluded.attempt_id,
		parent_attempt_id=excluded.parent_attempt_id,
		session_ref=excluded.session_ref,
		parent_session_ref=excluded.parent_session_ref,
		target_attempt_id=excluded.target_attempt_id,
		target_session_ref=excluded.target_session_ref,
		kind=excluded.kind,
		reason=excluded.reason,
		branch_name=excluded.branch_name,
		workspace_path=excluded.workspace_path,
		validation_delta=excluded.validation_delta,
		merge_rule=excluded.merge_rule,
		lease_state=excluded.lease_state,
		context_signal=excluded.context_signal,
		input_tokens=excluded.input_tokens,
		output_tokens=excluded.output_tokens,
		total_tokens=excluded.total_tokens,
		context_window_tokens=excluded.context_window_tokens,
		created_at=excluded.created_at`,
		decision.DecisionID, decision.ProjectID, decision.RecordID, decision.ItemID, decision.Runner, decision.WorkRevision, decision.AttemptID, decision.ParentAttemptID, decision.SessionRef, decision.ParentSessionRef, decision.TargetAttemptID, decision.TargetSessionRef, decision.Kind, decision.Reason, decision.BranchName, decision.WorkspacePath, decision.ValidationDelta, decision.MergeRule, decision.LeaseState, decision.ContextSignal, decision.InputTokens, decision.OutputTokens, decision.TotalTokens, decision.ContextWindowTokens, decision.CreatedAt)
	return decision, err
}

// deterministicSupervisorDecisionID makes replaying the same durable decision
// converge on one row. CreatedAt is intentionally excluded: a restart may
// reconstruct the decision at a different wall-clock instant, but it must not
// create a second request or event for the same transition.
func deterministicSupervisorDecisionID(decision RuntimeSupervisorDecision) string {
	reasonIdentity := strings.TrimSpace(decision.Reason)
	if strings.TrimSpace(decision.ContextSignal) == "external_loop" {
		const prefix = "external loop escalation event "
		if strings.HasPrefix(reasonIdentity, prefix) {
			if eventID, _, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(reasonIdentity, prefix)), ":"); ok {
				reasonIdentity = prefix + strings.TrimSpace(eventID)
			}
		}
	}
	parts := []string{
		strings.TrimSpace(decision.ProjectID),
		strings.TrimSpace(decision.RecordID),
		strings.TrimSpace(decision.ItemID),
		strings.TrimSpace(decision.Runner),
		strconv.Itoa(decision.WorkRevision),
		strings.TrimSpace(decision.AttemptID),
		strings.TrimSpace(decision.ParentAttemptID),
		strings.TrimSpace(decision.SessionRef),
		strings.TrimSpace(decision.ParentSessionRef),
		strings.TrimSpace(decision.TargetAttemptID),
		strings.TrimSpace(decision.TargetSessionRef),
		strings.TrimSpace(decision.Kind),
		reasonIdentity,
		strings.TrimSpace(decision.BranchName),
		strings.TrimSpace(decision.WorkspacePath),
		strings.TrimSpace(decision.ValidationDelta),
		strings.TrimSpace(decision.MergeRule),
		strings.TrimSpace(decision.LeaseState),
		strings.TrimSpace(decision.ContextSignal),
		strconv.Itoa(decision.InputTokens),
		strconv.Itoa(decision.OutputTokens),
		strconv.Itoa(decision.TotalTokens),
		strconv.Itoa(decision.ContextWindowTokens),
	}
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "decision-" + hex.EncodeToString(digest[:])
}

func (s *RuntimeStore) SaveSupervisorDecision(decision SupervisorDecision) (SupervisorDecision, error) {
	return s.SaveRuntimeSupervisorDecision(decision)
}

func (s *RuntimeStore) ListRuntimeSupervisorDecisionsForRun(projectID, recordID string) ([]RuntimeSupervisorDecision, error) {
	rows, err := s.query(`SELECT decision_id, project_id, record_id, item_id, runner, work_revision, attempt_id, parent_attempt_id, session_ref, parent_session_ref, target_attempt_id, target_session_ref, kind, reason, branch_name, workspace_path, validation_delta, merge_rule, lease_state, context_signal, input_tokens, output_tokens, total_tokens, context_window_tokens, created_at
		FROM supervisor_decisions
		WHERE project_id = ? AND record_id = ?
		ORDER BY created_at ASC, decision_id ASC`, projectID, recordID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuntimeSupervisorDecisions(rows)
}

func (s *RuntimeStore) ListSupervisorDecisionsForRun(projectID, recordID string) ([]SupervisorDecision, error) {
	return s.ListRuntimeSupervisorDecisionsForRun(projectID, recordID)
}

// ExternalLoopSupervisorDecisionRecorded is the secondary-effect checkpoint
// for an external-loop escalation. The event ledger is not enough: a crash
// after event admission but before the canonical supervisor decision must be
// retried, while a decision that already exists must not be emitted twice.
func (s *RuntimeStore) ExternalLoopSupervisorDecisionRecorded(projectID, recordID, eventID string) (bool, error) {
	projectID, recordID, eventID = strings.TrimSpace(projectID), strings.TrimSpace(recordID), strings.TrimSpace(eventID)
	if projectID == "" || recordID == "" || eventID == "" {
		return false, nil
	}
	rows, err := s.query(`SELECT kind, reason FROM supervisor_decisions
		WHERE project_id = ? AND record_id = ? AND context_signal = 'external_loop'`, projectID, recordID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	prefix := "external loop escalation event " + eventID + ":"
	for rows.Next() {
		var kind, reason string
		if err := rows.Scan(&kind, &reason); err != nil {
			return false, err
		}
		if strings.TrimSpace(kind) == string(SupervisorDecisionStopForHuman) && strings.HasPrefix(strings.TrimSpace(reason), prefix) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *RuntimeStore) ListRuntimeSupervisorDecisionsForAttempt(attemptID string) ([]RuntimeSupervisorDecision, error) {
	rows, err := s.query(`SELECT decision_id, project_id, record_id, item_id, runner, work_revision, attempt_id, parent_attempt_id, session_ref, parent_session_ref, target_attempt_id, target_session_ref, kind, reason, branch_name, workspace_path, validation_delta, merge_rule, lease_state, context_signal, input_tokens, output_tokens, total_tokens, context_window_tokens, created_at
		FROM supervisor_decisions
		WHERE attempt_id = ? OR target_attempt_id = ?
		ORDER BY created_at ASC, decision_id ASC`, attemptID, attemptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanRuntimeSupervisorDecisions(rows)
}

func scanRuntimeSupervisorDecisions(rows *sql.Rows) ([]RuntimeSupervisorDecision, error) {
	var out []RuntimeSupervisorDecision
	for rows.Next() {
		var decision RuntimeSupervisorDecision
		if err := rows.Scan(&decision.DecisionID, &decision.ProjectID, &decision.RecordID, &decision.ItemID, &decision.Runner, &decision.WorkRevision, &decision.AttemptID, &decision.ParentAttemptID, &decision.SessionRef, &decision.ParentSessionRef, &decision.TargetAttemptID, &decision.TargetSessionRef, &decision.Kind, &decision.Reason, &decision.BranchName, &decision.WorkspacePath, &decision.ValidationDelta, &decision.MergeRule, &decision.LeaseState, &decision.ContextSignal, &decision.InputTokens, &decision.OutputTokens, &decision.TotalTokens, &decision.ContextWindowTokens, &decision.CreatedAt); err != nil {
			return nil, err
		}
		if decision.AttemptID == "" {
			decision.AttemptID = decision.TargetAttemptID
		}
		if decision.SessionRef == "" {
			decision.SessionRef = decision.TargetSessionRef
		}
		out = append(out, decision)
	}
	return out, rows.Err()
}

func (s *RuntimeStore) UpsertApplyInput(input RuntimeApplyInput) (RuntimeApplyInput, error) {
	if strings.TrimSpace(input.ProjectID) == "" {
		return input, tuskerError(errorInvalidArg, "apply input project_id is required")
	}
	if strings.TrimSpace(input.RecordID) == "" {
		return input, tuskerError(errorInvalidArg, "apply input record_id is required")
	}
	if strings.TrimSpace(input.Path) == "" {
		return input, tuskerError(errorInvalidArg, "apply input path is required")
	}
	if strings.TrimSpace(input.Sha256) == "" {
		return input, tuskerError(errorInvalidArg, "apply input sha256 is required")
	}
	if strings.TrimSpace(input.Kind) == "" {
		input.Kind = "patch"
	}
	if strings.TrimSpace(input.CreatedAt) == "" {
		input.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.exec(`INSERT INTO apply_inputs (
		project_id, record_id, item_id, runner, job_id, attempt_id, event_id, work_revision, path, rel_path, sha256, kind, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(project_id, record_id, sha256, path) DO UPDATE SET
		item_id=excluded.item_id,
		runner=excluded.runner,
		job_id=excluded.job_id,
		attempt_id=excluded.attempt_id,
		event_id=excluded.event_id,
		work_revision=excluded.work_revision,
		rel_path=excluded.rel_path,
		kind=excluded.kind`,
		input.ProjectID, input.RecordID, input.ItemID, input.Runner, input.JobID, input.AttemptID, input.EventID, input.WorkRevision, input.Path, input.RelPath, input.Sha256, input.Kind, input.CreatedAt)
	return input, err
}

func (s *RuntimeStore) ListApplyInputsForRun(projectID, recordID string) ([]RuntimeApplyInput, error) {
	events, err := s.ListExternalLoopEvents(projectID, recordID)
	if err != nil {
		return nil, err
	}
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		if strings.TrimSpace(event.Status) == "blocked" ||
			normalizeExternalLoopStage(event.Stage) != externalLoopStageCollected ||
			normalizeExternalLoopAction(event.Action) != externalLoopActionApplyPatch {
			continue
		}
		revisionText, _ := externalLoopEventRevisionMaterial(event)
		revision, parseErr := strconv.Atoi(revisionText)
		if parseErr != nil {
			continue
		}
		return s.ListApplyInputsForRunScope(projectID, recordID, revision, event.EventID, event.JobID)
	}
	// Unbound rows have no durable event/job identity. Without a live run
	// scope, returning them would revive legacy or stale provider artifacts.
	return nil, nil
}

// ApplyInputRecordIDs names the records holding any apply input in a project.
// Every scoped apply-input read filters on project and record, so a record
// absent here has no current inputs and needs no per-run event lookup.
func (s *RuntimeStore) ApplyInputRecordIDs(projectID string) (map[string]bool, error) {
	rows, err := s.query(`SELECT DISTINCT record_id FROM apply_inputs WHERE project_id = ?`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var recordID string
		if err := rows.Scan(&recordID); err != nil {
			return nil, err
		}
		out[recordID] = true
	}
	return out, rows.Err()
}

// ListApplyInputsForRunScope returns only inputs belonging to one task
// revision and an admitted collection event or explicitly named provider job.
func (s *RuntimeStore) ListApplyInputsForRunScope(projectID, recordID string, workRevision int, eventID, jobID string) ([]RuntimeApplyInput, error) {
	if strings.TrimSpace(eventID) == "" && strings.TrimSpace(jobID) == "" {
		return nil, nil
	}
	return s.listApplyInputsForRun(projectID, recordID, true, workRevision, eventID, jobID)
}

func (s *RuntimeStore) listApplyInputsForRun(projectID, recordID string, scoped bool, workRevision int, eventID, jobID string) ([]RuntimeApplyInput, error) {
	query := `SELECT project_id, record_id, item_id, runner, job_id, attempt_id, event_id, work_revision, path, rel_path, sha256, kind, created_at
		FROM apply_inputs
		WHERE project_id = ? AND record_id = ?`
	args := []any{projectID, recordID}
	if scoped {
		query += ` AND work_revision = ?`
		args = append(args, workRevision)
		if strings.TrimSpace(eventID) != "" {
			// Inputs are normally bound to the admitted event. Keep unbound rows
			// for the same event/job visible only during the crash window, and only
			// when the provider job identity is present.
			query += ` AND event_id = ?`
			args = append(args, eventID)
			if strings.TrimSpace(jobID) != "" {
				query = strings.TrimSuffix(query, " AND event_id = ?")
				query += ` AND (event_id = ? OR (event_id = '' AND job_id = ? AND NOT EXISTS (
					SELECT 1 FROM apply_inputs current_input
					WHERE current_input.project_id = apply_inputs.project_id
					  AND current_input.record_id = apply_inputs.record_id
					  AND current_input.work_revision = apply_inputs.work_revision
					  AND current_input.event_id = ?
				)))`
				args = append(args, jobID, eventID)
			}
		} else if strings.TrimSpace(jobID) != "" {
			query += ` AND event_id = '' AND job_id = ?`
			args = append(args, jobID)
		} else {
			query += ` AND event_id = ''`
		}
	}
	query += `
		ORDER BY created_at ASC, rel_path ASC, path ASC`
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RuntimeApplyInput
	for rows.Next() {
		var input RuntimeApplyInput
		if err := rows.Scan(&input.ProjectID, &input.RecordID, &input.ItemID, &input.Runner, &input.JobID, &input.AttemptID, &input.EventID, &input.WorkRevision, &input.Path, &input.RelPath, &input.Sha256, &input.Kind, &input.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, input)
	}
	return out, rows.Err()
}

func (s *RuntimeStore) BindApplyInputsToExternalEvent(projectID, recordID string, workRevision int, jobID, eventID string) error {
	projectID = strings.TrimSpace(projectID)
	recordID = strings.TrimSpace(recordID)
	jobID = strings.TrimSpace(jobID)
	eventID = strings.TrimSpace(eventID)
	if projectID == "" || recordID == "" || jobID == "" || eventID == "" {
		return nil
	}
	_, err := s.exec(`UPDATE apply_inputs
		SET event_id = ?
		WHERE project_id = ? AND record_id = ? AND work_revision = ? AND job_id = ? AND event_id = ''`,
		eventID, projectID, recordID, workRevision, jobID)
	return err
}

const externalLoopCapsSettingPrefix = "external_loop_caps:"

func externalLoopCapsSettingKey(projectID, recordID string) string {
	return externalLoopCapsSettingPrefix + strings.TrimSpace(projectID) + ":" + strings.TrimSpace(recordID)
}

type ExternalLoopAdmission struct {
	Event             ExternalLoopEvent
	Created           bool
	Counters          ExternalLoopCounters
	ProjectedCounters ExternalLoopCounters
	Caps              ExternalLoopCaps
	Blockers          []string
}

type externalLoopCapsState struct {
	Caps             ExternalLoopCaps `json:"caps"`
	FirstAdmissionAt string           `json:"first_admission_at,omitempty"`
}

func decodeExternalLoopCapsState(raw string) (externalLoopCapsState, error) {
	var envelope struct {
		Caps             *ExternalLoopCaps `json:"caps"`
		FirstAdmissionAt string            `json:"first_admission_at"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
		return externalLoopCapsState{}, err
	}
	if envelope.Caps != nil {
		return externalLoopCapsState{Caps: normalizeExternalLoopCaps(*envelope.Caps), FirstAdmissionAt: strings.TrimSpace(envelope.FirstAdmissionAt)}, nil
	}
	var legacy ExternalLoopCaps
	if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
		return externalLoopCapsState{}, err
	}
	return externalLoopCapsState{Caps: normalizeExternalLoopCaps(legacy)}, nil
}

func (s *RuntimeStore) loadExternalLoopCapsTx(tx *sql.Tx, projectID, recordID string) (externalLoopCapsState, bool, error) {
	var raw string
	err := tx.QueryRow(`SELECT value FROM daemon_settings WHERE key = ?`, externalLoopCapsSettingKey(projectID, recordID)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return externalLoopCapsState{}, false, nil
	}
	if err != nil {
		return externalLoopCapsState{}, false, err
	}
	state, err := decodeExternalLoopCapsState(raw)
	if err != nil {
		return externalLoopCapsState{}, false, fmt.Errorf("stored external loop caps are invalid: %w", err)
	}
	return state, true, nil
}

func (s *RuntimeStore) ExternalLoopCapsFor(projectID, recordID string) (ExternalLoopCaps, bool, error) {
	var raw string
	err := s.queryRowScan(`SELECT value FROM daemon_settings WHERE key = ?`, []any{externalLoopCapsSettingKey(projectID, recordID)}, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ExternalLoopCaps{}, false, nil
	}
	if err != nil {
		return ExternalLoopCaps{}, false, err
	}
	state, err := decodeExternalLoopCapsState(raw)
	if err != nil {
		return ExternalLoopCaps{}, false, fmt.Errorf("stored external loop caps are invalid: %w", err)
	}
	return state.Caps, true, nil
}

func mergeExternalLoopCaps(base, overrides ExternalLoopCaps) ExternalLoopCaps {
	if overrides.MaxCycles > 0 {
		base.MaxCycles = overrides.MaxCycles
	}
	if overrides.MaxRepairContinuations > 0 {
		base.MaxRepairContinuations = overrides.MaxRepairContinuations
	}
	if overrides.MaxExternalThreads > 0 {
		base.MaxExternalThreads = overrides.MaxExternalThreads
	}
	if overrides.WallClockTimeoutHours > 0 {
		base.WallClockTimeoutHours = overrides.WallClockTimeoutHours
	}
	return normalizeExternalLoopCaps(base)
}

func parseExternalLoopAdmissionTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, fmt.Errorf("timestamp is empty")
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, value)
	}
	if err != nil {
		return time.Time{}, err
	}
	return parsed.UTC(), nil
}

func earliestExternalLoopAdmissionAt(events []ExternalLoopEvent) string {
	var earliest time.Time
	for _, event := range events {
		parsed, err := parseExternalLoopAdmissionTime(event.CreatedAt)
		if err != nil || parsed.IsZero() || (!earliest.IsZero() && !parsed.Before(earliest)) {
			continue
		}
		earliest = parsed
	}
	if earliest.IsZero() {
		return ""
	}
	return earliest.Format(time.RFC3339Nano)
}

func externalLoopWallClockTimeoutBlocker(firstAdmissionAt string, caps ExternalLoopCaps, now time.Time) string {
	started, err := parseExternalLoopAdmissionTime(firstAdmissionAt)
	if err != nil || caps.WallClockTimeoutHours <= 0 {
		return ""
	}
	deadline := started.Add(time.Duration(caps.WallClockTimeoutHours) * time.Hour)
	if now.UTC().Before(deadline) {
		return ""
	}
	return fmt.Sprintf("external loop wall-clock timeout reached: started %s, deadline %s", started.Format(time.RFC3339Nano), deadline.Format(time.RFC3339Nano))
}

func scanExternalLoopEvent(scan func(...any) error) (ExternalLoopEvent, error) {
	var event ExternalLoopEvent
	err := scan(&event.EventID, &event.ProjectID, &event.RecordID, &event.ItemID, &event.Runner, &event.JobID, &event.AttemptID, &event.Stage, &event.Action, &event.Status, &event.Reason, &event.PayloadJSON, &event.IdempotencyKey, &event.CreatedAt)
	return event, err
}

func externalApplyScope(event ExternalLoopEvent) (revision, jobID string) {
	if strings.TrimSpace(event.Status) == "blocked" ||
		normalizeExternalLoopStage(event.Stage) != externalLoopStageCollected ||
		normalizeExternalLoopAction(event.Action) != externalLoopActionApplyPatch {
		return "", ""
	}
	revision, _ = externalLoopEventRevisionMaterial(event)
	return revision, strings.TrimSpace(event.JobID)
}

func listExternalLoopEventsTx(tx *sql.Tx, projectID, recordID string) ([]ExternalLoopEvent, error) {
	rows, err := tx.Query(`SELECT event_id, project_id, record_id, item_id, runner, job_id, attempt_id, stage, action, status, reason, payload_json, idempotency_key, created_at
		FROM external_loop_events
		WHERE project_id = ? AND record_id = ?
		ORDER BY created_at ASC, event_id ASC`, projectID, recordID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []ExternalLoopEvent
	for rows.Next() {
		event, err := scanExternalLoopEvent(rows.Scan)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func (s *RuntimeStore) AdmitExternalLoopEvent(event ExternalLoopEvent, caps ExternalLoopCaps, capsExplicit bool, blockers []string) (ExternalLoopAdmission, error) {
	if capsExplicit {
		return s.AdmitExternalLoopEventWithOverrides(event, caps, caps, true, blockers)
	}
	return s.AdmitExternalLoopEventWithOverrides(event, caps, ExternalLoopCaps{}, false, blockers)
}

func (s *RuntimeStore) AdmitExternalLoopEventWithOverrides(event ExternalLoopEvent, caps, overrides ExternalLoopCaps, capsExplicit bool, blockers []string) (ExternalLoopAdmission, error) {
	if strings.TrimSpace(event.ProjectID) == "" {
		return ExternalLoopAdmission{}, tuskerError(errorInvalidArg, "project_id is required")
	}
	if strings.TrimSpace(event.RecordID) == "" {
		return ExternalLoopAdmission{}, tuskerError(errorInvalidArg, "record_id is required")
	}
	if strings.TrimSpace(event.Stage) == "" {
		return ExternalLoopAdmission{}, tuskerError(errorInvalidArg, "external loop stage is required")
	}
	if strings.TrimSpace(event.Action) == "" {
		return ExternalLoopAdmission{}, tuskerError(errorInvalidArg, "external loop action is required")
	}
	caps = normalizeExternalLoopCaps(caps)
	if strings.TrimSpace(event.IdempotencyKey) == "" {
		event.IdempotencyKey = externalLoopIdempotencyKey(event)
	}
	if strings.TrimSpace(event.EventID) == "" {
		event.EventID = newRecordID()
	}
	if strings.TrimSpace(event.CreatedAt) == "" {
		event.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	admission := ExternalLoopAdmission{}
	err := s.withBusyRetry(func() error {
		admission = ExternalLoopAdmission{}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		storedCaps, foundCaps, err := s.loadExternalLoopCapsTx(tx, event.ProjectID, event.RecordID)
		if err != nil {
			return err
		}
		effectiveCaps := caps
		firstAdmissionAt := ""
		if foundCaps {
			effectiveCaps = storedCaps.Caps
			firstAdmissionAt = storedCaps.FirstAdmissionAt
		}
		if capsExplicit {
			// An explicit CLI override applies on the first admission as well as
			// after restart. Once a persisted envelope exists, merge only the
			// fields the caller actually supplied so an unrelated/defaulted cap
			// cannot silently relax the durable authority.
			effectiveCaps = mergeExternalLoopCaps(effectiveCaps, overrides)
		}

		events, err := listExternalLoopEventsTx(tx, event.ProjectID, event.RecordID)
		if err != nil {
			return err
		}
		if firstAdmissionAt == "" {
			firstAdmissionAt = earliestExternalLoopAdmissionAt(events)
			if firstAdmissionAt == "" {
				firstAdmissionAt = event.CreatedAt
			}
		}
		if _, err := parseExternalLoopAdmissionTime(firstAdmissionAt); err != nil {
			return fmt.Errorf("external loop first admission timestamp is invalid: %w", err)
		}
		state := externalLoopCapsState{Caps: effectiveCaps, FirstAdmissionAt: firstAdmissionAt}
		if !foundCaps || storedCaps.Caps != effectiveCaps || storedCaps.FirstAdmissionAt != firstAdmissionAt {
			rawCaps, marshalErr := json.Marshal(state)
			if marshalErr != nil {
				return marshalErr
			}
			if _, err := tx.Exec(`INSERT INTO daemon_settings (key, value) VALUES (?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value`, externalLoopCapsSettingKey(event.ProjectID, event.RecordID), string(rawCaps)); err != nil {
				return err
			}
		}
		admission.Caps = effectiveCaps
		current := externalLoopCountersForEvents(events)
		reservedThreads, err := externalThreadReservationCountTx(tx, event.ProjectID, event.RecordID)
		if err != nil {
			return err
		}
		current.ExternalThreads = maxInt(current.ExternalThreads, reservedThreads)
		admission.Counters = current
		findExisting := func(key string) (*ExternalLoopEvent, error) {
			row := tx.QueryRow(`SELECT event_id, project_id, record_id, item_id, runner, job_id, attempt_id, stage, action, status, reason, payload_json, idempotency_key, created_at
				FROM external_loop_events WHERE project_id = ? AND record_id = ? AND idempotency_key = ?`, event.ProjectID, event.RecordID, key)
			found, scanErr := scanExternalLoopEvent(row.Scan)
			if errors.Is(scanErr, sql.ErrNoRows) {
				return nil, nil
			}
			if scanErr != nil {
				return nil, scanErr
			}
			return &found, nil
		}
		findSameTransition := func(candidateAction string) *ExternalLoopEvent {
			for i := range events {
				candidate := events[i]
				if normalizeExternalLoopStage(candidate.Stage) != normalizeExternalLoopStage(event.Stage) ||
					normalizeExternalLoopAction(candidate.Action) != candidateAction ||
					strings.TrimSpace(candidate.JobID) != strings.TrimSpace(event.JobID) ||
					strings.TrimSpace(candidate.AttemptID) != strings.TrimSpace(event.AttemptID) {
					continue
				}
				candidateRevision, candidateMaterial := externalLoopEventRevisionMaterial(candidate)
				eventRevision, eventMaterial := externalLoopEventRevisionMaterial(event)
				if candidateRevision != eventRevision || candidateMaterial != eventMaterial {
					continue
				}
				return &candidate
			}
			return nil
		}
		action := normalizeExternalLoopAction(event.Action)
		if action == "" {
			return tuskerError(errorInvalidArg, "external loop action is invalid")
		}
		if externalLoopActionMayOpenExternalThread(action) && strings.TrimSpace(event.JobID) == "" {
			blockers = sortedUniqueStrings(append(blockers, "external thread action requires a stable provider job id"))
			event.PayloadJSON = externalLoopPayloadWithRequestedAction(event.PayloadJSON, action)
			event.Action = externalLoopActionEscalateHuman
			event.Status = "blocked"
			event.Reason = "external thread identity missing"
			event.PayloadJSON = externalLoopPayloadWithBlockers(event.PayloadJSON, blockers)
			event.IdempotencyKey = externalLoopIdempotencyKey(event)
			action = externalLoopActionEscalateHuman
		}
		if existing, err := findUnacknowledgedExternalLoopEscalationTx(tx, events, event); err != nil {
			return err
		} else if existing != nil {
			admission.Event = *existing
			admission.ProjectedCounters = current
			admission.Blockers = sortedUniqueStrings(append(append([]string{}, blockers...), externalLoopBlockersFromPayload(existing.PayloadJSON)...))
			return tx.Commit()
		}
		if existing, err := findExisting(event.IdempotencyKey); err != nil {
			return err
		} else if existing != nil {
			admission.Event = *existing
			admission.ProjectedCounters = current
			admission.Blockers = sortedUniqueStrings(append(append([]string{}, blockers...), externalLoopBlockersFromPayload(existing.PayloadJSON)...))
			return tx.Commit()
		}
		if existing := findSameTransition(action); existing != nil {
			admission.Event = *existing
			admission.ProjectedCounters = current
			admission.Blockers = sortedUniqueStrings(append(append([]string{}, blockers...), externalLoopBlockersFromPayload(existing.PayloadJSON)...))
			return tx.Commit()
		}
		event.Action = action
		admission.Blockers = sortedUniqueStrings(append([]string{}, blockers...))
		projected := externalLoopCountersWithEvent(current, event)
		if action != externalLoopActionEscalateHuman {
			capBlockers := externalLoopCapBlockers(effectiveCaps, current, projected, action)
			if timeoutBlocker := externalLoopWallClockTimeoutBlocker(firstAdmissionAt, effectiveCaps, time.Now().UTC()); timeoutBlocker != "" {
				capBlockers = append(capBlockers, timeoutBlocker)
			}
			if len(capBlockers) > 0 {
				admission.Blockers = sortedUniqueStrings(append(admission.Blockers, capBlockers...))
				event.PayloadJSON = externalLoopPayloadWithRequestedAction(event.PayloadJSON, action)
				event.Action = externalLoopActionEscalateHuman
				event.Status = "blocked"
				event.Reason = "external loop cap reached"
				event.PayloadJSON = externalLoopPayloadWithBlockers(event.PayloadJSON, admission.Blockers)
				event.IdempotencyKey = externalLoopIdempotencyKey(event)
				if existing, err := findExisting(event.IdempotencyKey); err != nil {
					return err
				} else if existing != nil {
					admission.Event = *existing
					admission.ProjectedCounters = current
					admission.Blockers = sortedUniqueStrings(append(admission.Blockers, externalLoopBlockersFromPayload(existing.PayloadJSON)...))
					return tx.Commit()
				} else if existing := findSameTransition(externalLoopActionEscalateHuman); existing != nil {
					admission.Event = *existing
					admission.ProjectedCounters = current
					admission.Blockers = sortedUniqueStrings(append(admission.Blockers, externalLoopBlockersFromPayload(existing.PayloadJSON)...))
					return tx.Commit()
				}
				projected = externalLoopCountersWithEvent(current, event)
			}
		}
		if event.Status == "" {
			event.Status = "ok"
			if len(admission.Blockers) > 0 {
				event.Status = "blocked"
			}
		}
		applyRevision, applyJobID := externalApplyScope(event)
		if _, err := tx.Exec(`INSERT INTO external_loop_events (
			event_id, project_id, record_id, item_id, runner, job_id, attempt_id, stage, action, status, reason, payload_json, idempotency_key, created_at, apply_work_revision, apply_job_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			event.EventID, event.ProjectID, event.RecordID, event.ItemID, event.Runner, event.JobID, event.AttemptID, event.Stage, event.Action, event.Status, event.Reason, event.PayloadJSON, event.IdempotencyKey, event.CreatedAt, applyRevision, applyJobID); err != nil {
			return err
		}
		admission.Event = event
		admission.Created = true
		admission.ProjectedCounters = projected
		return tx.Commit()
	})
	if err != nil {
		return ExternalLoopAdmission{}, err
	}
	return admission, nil
}

func externalLoopPayloadWithBlockers(raw string, blockers []string) string {
	payload := map[string]any{}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &payload)
	}
	payload["blockers"] = sortedUniqueStrings(blockers)
	encoded, err := json.Marshal(payload)
	if err != nil {
		return raw
	}
	return string(encoded)
}

func externalLoopPayloadWithRequestedAction(raw, action string) string {
	payload := map[string]any{}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &payload)
	}
	if strings.TrimSpace(action) != "" {
		if _, exists := payload["requested_action"]; !exists {
			payload["requested_action"] = normalizeExternalLoopAction(action)
		}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return raw
	}
	return string(encoded)
}

func externalLoopBlockersFromPayload(raw string) []string {
	var payload map[string]any
	if strings.TrimSpace(raw) == "" || json.Unmarshal([]byte(raw), &payload) != nil {
		return nil
	}
	return sortedUniqueStrings(normalizeList(payload["blockers"]))
}

func findUnacknowledgedExternalLoopEscalationTx(tx *sql.Tx, events []ExternalLoopEvent, candidate ExternalLoopEvent) (*ExternalLoopEvent, error) {
	candidateRevision, candidateMaterial := externalLoopEventRevisionMaterial(candidate)
	for index := range events {
		event := events[index]
		// An unacknowledged stop is scoped to the provider job and exact
		// material, not to a caller-supplied attempt spelling. Otherwise an
		// explicit advance could bypass the stop merely by supplying a new
		// attempt-id while requesting a different action variant.
		if normalizeExternalLoopAction(event.Action) != externalLoopActionEscalateHuman || strings.TrimSpace(event.Status) != "blocked" ||
			strings.TrimSpace(event.JobID) != strings.TrimSpace(candidate.JobID) {
			continue
		}
		eventRevision, eventMaterial := externalLoopEventRevisionMaterial(event)
		if eventRevision != candidateRevision || eventMaterial != candidateMaterial {
			continue
		}
		rows, err := tx.Query(`SELECT kind, reason FROM supervisor_decisions
			WHERE project_id = ? AND record_id = ? AND context_signal = 'external_loop'`, event.ProjectID, event.RecordID)
		if err != nil {
			return nil, err
		}
		prefix := "external loop escalation event " + strings.TrimSpace(event.EventID) + ":"
		recorded := false
		for rows.Next() {
			var kind, reason string
			if err := rows.Scan(&kind, &reason); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if strings.TrimSpace(kind) == string(SupervisorDecisionStopForHuman) && strings.HasPrefix(strings.TrimSpace(reason), prefix) {
				recorded = true
				break
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if !recorded {
			return &event, nil
		}
	}
	return nil, nil
}

func (s *RuntimeStore) SaveExternalLoopEvent(event ExternalLoopEvent) (ExternalLoopEvent, bool, error) {
	if strings.TrimSpace(event.ProjectID) == "" {
		return event, false, tuskerError(errorInvalidArg, "project_id is required")
	}
	if strings.TrimSpace(event.RecordID) == "" {
		return event, false, tuskerError(errorInvalidArg, "record_id is required")
	}
	if strings.TrimSpace(event.Stage) == "" {
		return event, false, tuskerError(errorInvalidArg, "external loop stage is required")
	}
	if strings.TrimSpace(event.Action) == "" {
		return event, false, tuskerError(errorInvalidArg, "external loop action is required")
	}
	if strings.TrimSpace(event.IdempotencyKey) == "" {
		event.IdempotencyKey = externalLoopIdempotencyKey(event)
	}
	if strings.TrimSpace(event.EventID) == "" {
		event.EventID = newRecordID()
	}
	if strings.TrimSpace(event.CreatedAt) == "" {
		event.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	var saved ExternalLoopEvent
	created := false
	err := s.withBusyRetry(func() error {
		created = false
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		applyRevision, applyJobID := externalApplyScope(event)
		result, err := tx.Exec(`INSERT INTO external_loop_events (
			event_id, project_id, record_id, item_id, runner, job_id, attempt_id, stage, action, status, reason, payload_json, idempotency_key, created_at, apply_work_revision, apply_job_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(project_id, record_id, idempotency_key) DO NOTHING`,
			event.EventID, event.ProjectID, event.RecordID, event.ItemID, event.Runner, event.JobID, event.AttemptID, event.Stage, event.Action, event.Status, event.Reason, event.PayloadJSON, event.IdempotencyKey, event.CreatedAt, applyRevision, applyJobID)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		created = rows == 1
		row := tx.QueryRow(`SELECT event_id, project_id, record_id, item_id, runner, job_id, attempt_id, stage, action, status, reason, payload_json, idempotency_key, created_at
			FROM external_loop_events WHERE project_id = ? AND record_id = ? AND idempotency_key = ?`, event.ProjectID, event.RecordID, event.IdempotencyKey)
		saved, err = scanExternalLoopEvent(row.Scan)
		if err != nil {
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		return event, false, err
	}
	return saved, created, nil
}

func (s *RuntimeStore) ListExternalLoopEvents(projectID, recordID string) ([]ExternalLoopEvent, error) {
	return s.listExternalLoopEvents(projectID, recordID, 0)
}

// LatestExternalApplyEvent reads one admitted collection for the current work
// revision and optional provider job. Polling does not load audit history or
// parse historical payloads.
func (s *RuntimeStore) LatestExternalApplyEvent(projectID, recordID string, workRevision int, jobID string) (*ExternalLoopEvent, error) {
	query := `SELECT event_id, project_id, record_id, item_id, runner, job_id, attempt_id, stage, action, status, reason, payload_json, idempotency_key, created_at
		FROM external_loop_events WHERE project_id = ? AND record_id = ? AND apply_work_revision = ? AND apply_work_revision <> ''`
	args := []any{projectID, recordID, strconv.Itoa(workRevision)}
	if jobID = strings.TrimSpace(jobID); jobID != "" {
		query += ` AND apply_job_id = ?`
		args = append(args, jobID)
	}
	query += ` ORDER BY created_at DESC, event_id DESC LIMIT 1`
	event, err := scanExternalLoopEvent(func(dest ...any) error {
		return s.queryRowScan(query, args, dest...)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &event, nil
}

func (s *RuntimeStore) ListExternalLoopEventsPage(projectID, recordID string, limit int) ([]ExternalLoopEvent, bool, error) {
	if limit <= 0 {
		return nil, false, fmt.Errorf("external event page requires a positive limit")
	}
	items, err := s.listExternalLoopEvents(projectID, recordID, limit+1)
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	return items, truncated, err
}

func (s *RuntimeStore) listExternalLoopEvents(projectID, recordID string, limit int) ([]ExternalLoopEvent, error) {
	query := `SELECT event_id, project_id, record_id, item_id, runner, job_id, attempt_id, stage, action, status, reason, payload_json, idempotency_key, created_at
		FROM external_loop_events
		WHERE project_id = ? AND record_id = ?
		ORDER BY created_at ASC, event_id ASC`
	args := []any{projectID, recordID}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExternalLoopEvent
	for rows.Next() {
		var event ExternalLoopEvent
		if err := rows.Scan(&event.EventID, &event.ProjectID, &event.RecordID, &event.ItemID, &event.Runner, &event.JobID, &event.AttemptID, &event.Stage, &event.Action, &event.Status, &event.Reason, &event.PayloadJSON, &event.IdempotencyKey, &event.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, event)
	}
	return out, rows.Err()
}

func (s *RuntimeStore) SaveSession(session RunnerSession) error {
	_, err := s.exec(`INSERT INTO sessions (
		project_id, record_id, runner, session_ref, last_message_ref, workspace_path, current_item_id, work_revision, last_attempt_id, state, resumable, started_at, last_seen_at, ended_at, last_error
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(project_id, session_ref) DO UPDATE SET
		record_id=excluded.record_id,
		runner=excluded.runner,
		last_message_ref=excluded.last_message_ref,
		workspace_path=excluded.workspace_path,
		current_item_id=excluded.current_item_id,
		work_revision=excluded.work_revision,
		last_attempt_id=excluded.last_attempt_id,
		state=excluded.state,
		resumable=excluded.resumable,
		started_at=excluded.started_at,
		last_seen_at=excluded.last_seen_at,
		ended_at=excluded.ended_at,
		last_error=excluded.last_error`,
		session.ProjectID, session.RecordID, session.Runner, session.SessionRef, session.LastMessageRef, session.WorkspacePath, session.CurrentItemID, session.WorkRevision, session.LastAttemptID, session.State, boolToInt(session.Resumable), session.StartedAt, session.LastSeenAt, session.EndedAt, session.LastError)
	return err
}

func (s *RuntimeStore) LatestSession(projectID, recordID, runner string) (*RunnerSession, error) {
	var session RunnerSession
	var resumable int
	err := s.queryRowScan(`SELECT project_id, record_id, runner, session_ref, last_message_ref, workspace_path, current_item_id, work_revision, last_attempt_id, state, resumable, started_at, last_seen_at, ended_at, last_error
		FROM sessions
		WHERE project_id = ? AND record_id = ? AND runner = ?
		ORDER BY last_seen_at DESC, started_at DESC
		LIMIT 1`, []any{projectID, recordID, runner}, &session.ProjectID, &session.RecordID, &session.Runner, &session.SessionRef, &session.LastMessageRef, &session.WorkspacePath, &session.CurrentItemID, &session.WorkRevision, &session.LastAttemptID, &session.State, &resumable, &session.StartedAt, &session.LastSeenAt, &session.EndedAt, &session.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	session.Resumable = resumable != 0
	return &session, nil
}

func (s *RuntimeStore) ListSessionsForRun(projectID, recordID, runner string) ([]RunnerSession, error) {
	query := `SELECT project_id, record_id, runner, session_ref, last_message_ref, workspace_path, current_item_id, work_revision, last_attempt_id, state, resumable, started_at, last_seen_at, ended_at, last_error
		FROM sessions
		WHERE project_id = ? AND record_id = ?`
	args := []any{projectID, recordID}
	if strings.TrimSpace(runner) != "" {
		query += ` AND runner = ?`
		args = append(args, runner)
	}
	query += ` ORDER BY last_seen_at DESC, started_at DESC, session_ref DESC`
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunnerSession
	for rows.Next() {
		var session RunnerSession
		var resumable int
		if err := rows.Scan(&session.ProjectID, &session.RecordID, &session.Runner, &session.SessionRef, &session.LastMessageRef, &session.WorkspacePath, &session.CurrentItemID, &session.WorkRevision, &session.LastAttemptID, &session.State, &resumable, &session.StartedAt, &session.LastSeenAt, &session.EndedAt, &session.LastError); err != nil {
			return nil, err
		}
		session.Resumable = resumable != 0
		out = append(out, session)
	}
	return out, rows.Err()
}

// ConfirmSessionResumable records that the provider confirmed a preassigned
// session, so later resume selection may use it.
func (s *RuntimeStore) ConfirmSessionResumable(projectID, sessionRef string) error {
	_, err := s.exec(`UPDATE sessions SET resumable = 1 WHERE project_id = ? AND session_ref = ? AND resumable = 0 AND state != 'closed'`, projectID, sessionRef)
	return err
}

func (s *RuntimeStore) MarkSessionState(projectID, sessionRef, state, endedAt, lastError string, resumable bool) error {
	_, err := s.exec(`UPDATE sessions
		SET state = ?, ended_at = ?, last_error = ?, resumable = resumable AND ?, last_seen_at = ?
		WHERE project_id = ? AND session_ref = ?`,
		state, endedAt, lastError, boolToInt(resumable), time.Now().UTC().Format(time.RFC3339), projectID, sessionRef)
	return err
}

func (s *RuntimeStore) GetSetting(key string) (string, error) {
	var value string
	err := s.queryRowScan(`SELECT value FROM daemon_settings WHERE key = ?`, []any{key}, &value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return value, err
}

func (s *RuntimeStore) SetSetting(key, value string) error {
	_, err := s.exec(`INSERT INTO daemon_settings (key, value)
		VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (s *RuntimeStore) SetSettingIfValue(key, expected, value string) (bool, error) {
	var result sql.Result
	var err error
	if expected == "" {
		result, err = s.exec(`INSERT INTO daemon_settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO NOTHING`, key, value)
	} else {
		result, err = s.exec(`UPDATE daemon_settings SET value = ? WHERE key = ? AND value = ?`, value, key, expected)
	}
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (s *RuntimeStore) DeleteSettingIfValue(key, expected string) error {
	_, err := s.exec(`DELETE FROM daemon_settings WHERE key = ? AND value = ?`, key, expected)
	return err
}

func (s *RuntimeStore) GlobalActiveRunLimit() (int, error) {
	value, err := s.GetSetting("max_active_runs")
	if err != nil {
		return 0, err
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, tuskerError(errorConfigInvalid, "daemon max_active_runs setting is invalid")
	}
	if parsed <= 0 {
		return 0, tuskerError(errorConfigInvalid, "daemon max_active_runs setting must be > 0")
	}
	return parsed, nil
}

func (s *RuntimeStore) SetGlobalActiveRunLimit(limit int) error {
	if limit <= 0 {
		return tuskerError(errorInvalidArg, "--max-active-runs must be > 0", withContext(map[string]any{"arg": "--max-active-runs", "value": limit}))
	}
	return s.SetSetting("max_active_runs", strconv.Itoa(limit))
}

func (s *RuntimeStore) DeleteRunsNotIn(projectID string, keepRecordIDs map[string]struct{}) error {
	rows, err := s.query(`SELECT record_id FROM runs WHERE project_id = ?`, projectID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var stale []string
	for rows.Next() {
		var recordID string
		if err := rows.Scan(&recordID); err != nil {
			return err
		}
		if _, ok := keepRecordIDs[recordID]; !ok {
			stale = append(stale, recordID)
		}
	}
	for _, recordID := range stale {
		if _, err := s.exec(`DELETE FROM external_loop_events WHERE project_id = ? AND record_id = ?`, projectID, recordID); err != nil {
			return err
		}
		if _, err := s.exec(`DELETE FROM supervisor_decisions WHERE project_id = ? AND record_id = ?`, projectID, recordID); err != nil {
			return err
		}
		if _, err := s.exec(`DELETE FROM runs WHERE project_id = ? AND record_id = ?`, projectID, recordID); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *RuntimeStore) DaemonStatus() (map[string]any, error) {
	liveness := readDaemonLiveness(s.stateRoot, time.Now().UTC())
	var projectCount int
	if err := s.queryRowScan(`SELECT COUNT(*) FROM projects`, nil, &projectCount); err != nil {
		return nil, err
	}
	projects, err := s.ListProjects()
	if err != nil {
		return nil, err
	}
	var runCount int
	if err := s.queryRowScan(`SELECT COUNT(*) FROM runs WHERE terminal = 0 AND lease_state IN ('claimed', 'running')`, nil, &runCount); err != nil {
		return nil, err
	}
	var parkedRunCount int
	if err := s.queryRowScan(`SELECT COUNT(*) FROM runs WHERE lease_state = ?`, []any{string(LeaseStateParkedNoProgress)}, &parkedRunCount); err != nil {
		return nil, err
	}
	var parkedNoProgressCount int
	if err := s.queryRowScan(`SELECT COUNT(*) FROM runs WHERE lease_state = 'parked_no_progress'`, nil, &parkedNoProgressCount); err != nil {
		return nil, err
	}
	globalReport, err := configResolveForRepo("", false, "runtime.max_active_runs")
	if err != nil {
		return nil, err
	}
	globalLimit := intFromAny(globalReport.Value)
	lastPollAt, err := s.GetSetting("daemon_last_poll_at")
	if err != nil {
		return nil, err
	}
	watchdogBeatAt, err := s.GetSetting("daemon_watchdog_beat_at")
	if err != nil {
		return nil, err
	}
	invariantCircuit, err := s.ReadInvariantCircuitStatus()
	if err != nil {
		return nil, err
	}
	crashLoop, err := s.ReadCrashLoopStatus()
	if err != nil {
		return nil, err
	}
	automationEnabled, err := s.GlobalAutomationEnabled()
	if err != nil {
		return nil, err
	}
	lastRestartCause, err := s.GetSetting(daemonLastRestartCauseKey)
	if err != nil {
		return nil, err
	}
	launchdInstalled, launchdPlistPath := false, ""
	if installed, path, err := daemonLaunchdInstalled(); err == nil {
		launchdInstalled = installed
		launchdPlistPath = path
	}
	invariantCircuitReason := ""
	if invariantCircuit.Open {
		invariantCircuitReason = invariantCircuitSummary(invariantCircuit)
	}
	diskPressure, err := s.DiskPressureStatus()
	if err != nil {
		return nil, err
	}
	source := "daemon.db"
	if globalLimit <= 0 {
		globalLimit = 2
		source = configSourceBuiltIn
	}
	daemonRunMode := "manual"
	if liveness.ManagedByLaunchd {
		daemonRunMode = "launchd"
	}
	return map[string]any{
		"state_root":                s.stateRoot,
		"runtime_store_path":        liveness.RuntimeStorePath,
		"daemon_alive":              liveness.Alive,
		"daemon_pid":                liveness.PID,
		"daemon_started_at":         liveness.StartedAt,
		"daemon_uptime_seconds":     liveness.UptimeSeconds,
		"daemon_serve_enabled":      liveness.ServeEnabled,
		"daemon_serve_addr":         liveness.ServeAddr,
		"daemon_serve_url":          daemonServeURL(liveness.ServeAddr),
		"daemon_managed_by_launchd": liveness.ManagedByLaunchd,
		"daemon_run_mode":           daemonRunMode,
		"daemon_last_restart_cause": lastRestartCause,
		"launchd_installed":         launchdInstalled,
		"launchd_plist_path":        launchdPlistPath,
		"daemon_last_poll_at":       lastPollAt,
		"daemon_watchdog_beat_at":   watchdogBeatAt,
		"projects":                  projectCount,
		"activeRuns":                runCount,
		"parkedNoProgressRuns":      parkedNoProgressCount,
		"max_active_runs":           globalLimit,
		"limit_source":              source,
		"default_limit_value":       2,
		"project_health":            projects,
		"crashLoop":                 crashLoop,
		"automation_global_enabled": automationEnabled,
		"invariantCircuit":          invariantCircuit,
		"invariant_circuit_open":    invariantCircuit.Open,
		"invariant_circuit_reason":  invariantCircuitReason,
		"disk_pressure":             diskPressure,
		"disk_pressure_state":       diskPressure.State,
		"disk_pressure_paused":      diskPressure.DispatchPaused,
	}, nil
}

func (s *RuntimeStore) TouchProjectPoll(projectID string) error {
	_, err := s.exec(`UPDATE projects SET last_poll_at = ?, health = ?, last_error = '' WHERE project_id = ?`, time.Now().UTC().Format(time.RFC3339), string(projectHealthHealthy), projectID)
	return err
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func projectKeyFromPath(repoRoot string) string {
	key := filepath.Base(repoRoot)
	if key == "" || key == "." || key == string(filepath.Separator) {
		key = "project"
	}
	return key
}

func newRegisteredProject(repoRoot, vaultRoot string) RegisteredProject {
	repoRoot = canonicalProjectPath(repoRoot)
	vaultRoot = canonicalProjectPath(vaultRoot)
	return RegisteredProject{
		ProjectID:    newRecordID(),
		ProjectKey:   projectKeyFromPath(repoRoot),
		Name:         filepath.Base(repoRoot),
		RepoRoot:     repoRoot,
		VaultRoot:    vaultRoot,
		WorkflowPath: workflowPath(vaultRoot),
		Enabled:      false,
		Health:       projectHealthDisabled,
	}
}

func (s *RuntimeStore) SaveRunAuthorization(auth RunAuthorization) error {
	if auth.ProjectID == "" || auth.RecordID == "" || auth.LeaseGeneration <= 0 || auth.Source == "" || auth.Actor == "" {
		return tuskerError(errorInvalidArg, "run authorization requires project, task, generation, source, and actor")
	}
	if auth.CreatedAt == "" {
		auth.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.exec(`INSERT INTO run_authorizations(project_id, record_id, lease_generation, attempt_id, source, actor, trigger, project_automation_enabled, created_at)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(project_id, record_id, lease_generation) DO UPDATE SET attempt_id=excluded.attempt_id, source=excluded.source, actor=excluded.actor, trigger=excluded.trigger, project_automation_enabled=excluded.project_automation_enabled, created_at=excluded.created_at`,
		auth.ProjectID, auth.RecordID, auth.LeaseGeneration, auth.AttemptID, auth.Source, auth.Actor, auth.Trigger, boolToInt(auth.ProjectAutomationEnabled), auth.CreatedAt)
	return err
}

func (s *RuntimeStore) LatestRunAuthorization(projectID, recordID string) (*RunAuthorization, error) {
	var auth RunAuthorization
	var enabled int
	err := s.queryRowScan(`SELECT project_id, record_id, lease_generation, attempt_id, source, actor, trigger, project_automation_enabled, created_at
		FROM run_authorizations WHERE project_id=? AND record_id=? ORDER BY lease_generation DESC LIMIT 1`, []any{projectID, recordID},
		&auth.ProjectID, &auth.RecordID, &auth.LeaseGeneration, &auth.AttemptID, &auth.Source, &auth.Actor, &auth.Trigger, &enabled, &auth.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	auth.ProjectAutomationEnabled = enabled != 0
	return &auth, nil
}

func (s *RuntimeStore) ListRunAuthorizations(projectID, recordID string) ([]RunAuthorization, error) {
	rows, err := s.db.Query(`SELECT project_id, record_id, lease_generation, attempt_id, source, actor, trigger, project_automation_enabled, created_at
		FROM run_authorizations WHERE project_id=? AND record_id=? ORDER BY lease_generation`, projectID, recordID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunAuthorization
	for rows.Next() {
		var auth RunAuthorization
		var enabled int
		if err := rows.Scan(&auth.ProjectID, &auth.RecordID, &auth.LeaseGeneration, &auth.AttemptID, &auth.Source, &auth.Actor, &auth.Trigger, &enabled, &auth.CreatedAt); err != nil {
			return nil, err
		}
		auth.ProjectAutomationEnabled = enabled != 0
		out = append(out, auth)
	}
	return out, rows.Err()
}

func (s *RuntimeStore) SaveRunIdentity(identity RunIdentityMetadata) error {
	if identity.ProjectID == "" || identity.RecordID == "" || identity.RepoRoot == "" || identity.WorkspacePath == "" || identity.WorkspaceMode == "" || identity.Runner == "" {
		return tuskerError(errorInvalidArg, "run identity requires project, task, repository, workspace, mode, and runner")
	}
	if identity.CreatedAt == "" {
		identity.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.exec(`INSERT INTO run_identity_metadata(project_id,record_id,repo_root,workspace_path,workspace_mode,runner,branch,head,created_at)
		VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(project_id,record_id) DO UPDATE SET repo_root=excluded.repo_root, workspace_path=excluded.workspace_path, workspace_mode=excluded.workspace_mode, runner=excluded.runner, branch=excluded.branch, head=excluded.head`,
		identity.ProjectID, identity.RecordID, identity.RepoRoot, identity.WorkspacePath, identity.WorkspaceMode, identity.Runner, identity.Branch, identity.Head, identity.CreatedAt)
	return err
}

func (s *RuntimeStore) RunIdentity(projectID, recordID string) (*RunIdentityMetadata, error) {
	var identity RunIdentityMetadata
	err := s.queryRowScan(`SELECT project_id,record_id,repo_root,workspace_path,workspace_mode,runner,branch,head,created_at FROM run_identity_metadata WHERE project_id=? AND record_id=?`, []any{projectID, recordID},
		&identity.ProjectID, &identity.RecordID, &identity.RepoRoot, &identity.WorkspacePath, &identity.WorkspaceMode, &identity.Runner, &identity.Branch, &identity.Head, &identity.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &identity, nil
}
