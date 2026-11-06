package main

import "time"

const WorkMeasurementSchema = "tusker.work-measurement/v1"
const WorkMeasurementCollectorVersion = "1"

// WorkMeasurementValue preserves unknown separately from an observed zero.
type WorkMeasurementValue struct {
	Value        *float64                `json:"value"`
	Availability string                  `json:"availability"`
	Reason       string                  `json:"reason,omitempty"`
	Sources      []WorkMeasurementSource `json:"sources"`
}

type WorkMeasurementSource struct {
	ProjectID    string `json:"project_id"`
	TaskID       string `json:"task_id,omitempty"`
	AttemptID    string `json:"attempt_id,omitempty"`
	File         string `json:"file"`
	EventID      string `json:"event_id,omitempty"`
	TurnID       string `json:"turn_id,omitempty"`
	StartLine    int    `json:"start_line,omitempty"`
	EndLine      int    `json:"end_line,omitempty"`
	ContentID    string `json:"content_id,omitempty"`
	Availability string `json:"availability"`
	Reason       string `json:"reason,omitempty"`
}

type WorkMeasurementAttribution struct {
	State      string `json:"state"`
	Basis      string `json:"basis"`
	Confidence string `json:"confidence"`
}

type WorkMeasurementUsage struct {
	Semantics         string                  `json:"semantics,omitempty"`
	Accounting        string                  `json:"accounting,omitempty"`
	Effort            string                  `json:"effort,omitempty"`
	CachedInputTokens WorkMeasurementValue    `json:"cached_input_tokens"`
	UnknownFields     map[string]any          `json:"unknown_fields,omitempty"`
	ID                string                  `json:"id"`
	Scope             string                  `json:"scope"`
	Model             string                  `json:"model,omitempty"`
	InputTokens       WorkMeasurementValue    `json:"input_tokens"`
	OutputTokens      WorkMeasurementValue    `json:"output_tokens"`
	TotalTokens       WorkMeasurementValue    `json:"total_tokens"`
	Sources           []WorkMeasurementSource `json:"sources"`
}

type WorkMeasurementAttempt struct {
	ActiveIntervals  []WorkMeasurementInterval  `json:"active_intervals"`
	WaitingIntervals []WorkMeasurementInterval  `json:"waiting_intervals"`
	Commands         []WorkMeasurementCommand   `json:"commands"`
	AttemptID        string                     `json:"attempt_id"`
	ParentAttemptID  string                     `json:"parent_attempt_id,omitempty"`
	Outcome          string                     `json:"outcome"`
	Provider         string                     `json:"provider,omitempty"`
	SessionID        string                     `json:"session_id,omitempty"`
	Model            string                     `json:"model,omitempty"`
	Effort           string                     `json:"effort,omitempty"`
	StartedAt        string                     `json:"started_at,omitempty"`
	FinishedAt       string                     `json:"finished_at,omitempty"`
	Attribution      WorkMeasurementAttribution `json:"attribution"`
	Configuration    WorkMeasurementSource      `json:"configuration"`
	Sources          []WorkMeasurementSource    `json:"sources"`
	Usage            []WorkMeasurementUsage     `json:"usage"`
	Diagnostics      []string                   `json:"diagnostics"`
}

type WorkMeasurementTask struct {
	CreatedAt      string                   `json:"created_at,omitempty"`
	ClosedAt       string                   `json:"closed_at,omitempty"`
	CommandChecks  *bool                    `json:"command_checks"`
	ReviewAccepted *bool                    `json:"review_accepted"`
	LaterRework    *bool                    `json:"later_rework"`
	TaskID         string                   `json:"task_id"`
	State          string                   `json:"state"`
	Sources        []WorkMeasurementSource  `json:"sources"`
	Attempts       []WorkMeasurementAttempt `json:"attempts"`
	Diagnostics    []string                 `json:"diagnostics"`
}

type WorkMeasurement struct {
	Signals          *WorkMeasurementSignals             `json:"signals,omitempty"`
	Commands         []WorkMeasurementCommandObservation `json:"commands"`
	Rework           []WorkMeasurementReworkObservation  `json:"rework"`
	Metrics          *WorkMeasurementMetrics             `json:"metrics,omitempty"`
	Transcripts      []WorkMeasurementTranscript         `json:"transcripts"`
	Schema           string                              `json:"schema"`
	CollectorVersion string                              `json:"collector_version"`
	CapturedAt       time.Time                           `json:"captured_at"`
	ProjectID        string                              `json:"project_id"`
	CohortID         string                              `json:"cohort_id,omitempty"`
	TaskIDs          []string                            `json:"task_ids"`
	Tasks            []WorkMeasurementTask               `json:"tasks"`
	Complete         bool                                `json:"complete"`
	Diagnostics      []string                            `json:"diagnostics"`
}

type WorkMeasurementCollectOptions struct {
	StateRoot string
	ProjectID string
	CohortID  string
	TaskIDs   []string
	// TaskStates are caller-observed tracker states, never inferred from run success.
	TaskStates         map[string]string
	CapturedAt         time.Time
	MaxTasks           int
	MaxAttemptsPerTask int
	MaxTurnsPerAttempt int
	// afterRead is a test seam for source-change detection.
	afterRead func()
}
