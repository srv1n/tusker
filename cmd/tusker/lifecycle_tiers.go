package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// Task lifecycle tiers. They are computed from each record's own timestamps;
// nothing is stored and, except for archiving, nothing moves on disk.
//
//   - active: touched within lifecycle.dormant_days, or ready, rework, in
//     review, in progress or claimed (`tusker start`).
//   - dormant: open but untouched for lifecycle.dormant_days. Hidden from
//     `tusker now`, `tusker list` defaults, wave views and the UI lists behind
//     one "N dormant" line. Any write to the task (edit, start, done, park)
//     sets updated_at and so wakes it.
//   - archived: closed lifecycle.archive_days ago and moved to
//     .tusker/archive/<YYYY-MM>/ by `tusker archive` (see archive_cmd.go).
//   - still wanted?: open and untouched for lifecycle.still_wanted_days;
//     `tusker tidy` lists them for a decision and never cancels them itself.

const (
	lifecycleActive   = "active"
	lifecycleDormant  = "dormant"
	lifecycleClosed   = "closed"
	lifecycleArchived = "archived"
)

type lifecycleConfig struct {
	DormantDays     int
	ArchiveDays     int
	StillWantedDays int
	// ActiveHours is the in-flight window: a commit, worktree or edit younger
	// than this marks its task as being worked on (see inflight.go).
	ActiveHours int
}

func defaultLifecycleConfig() lifecycleConfig {
	return lifecycleConfig{DormantDays: 14, ArchiveDays: 30, StillWantedDays: 60, ActiveHours: defaultActiveHours}
}

type cachedLifecycleConfig struct {
	cfg lifecycleConfig
	at  time.Time
}

// lifecycleConfigCache keeps one resolved config per vault for a minute, so
// per-task callers (the serve task list) do not re-read config files.
var lifecycleConfigCache sync.Map

// loadLifecycleConfig reads lifecycle.dormant_days, lifecycle.archive_days and
// lifecycle.still_wanted_days and lifecycle.active_hours; a missing or
// non-positive value keeps the default.
func loadLifecycleConfig(vaultPath string) lifecycleConfig {
	if cached, ok := lifecycleConfigCache.Load(vaultPath); ok && time.Since(cached.(cachedLifecycleConfig).at) < time.Minute {
		return cached.(cachedLifecycleConfig).cfg
	}
	cfg := readLifecycleConfig(vaultPath)
	lifecycleConfigCache.Store(vaultPath, cachedLifecycleConfig{cfg: cfg, at: time.Now()})
	return cfg
}

func readLifecycleConfig(vaultPath string) lifecycleConfig {
	cfg := defaultLifecycleConfig()
	if strings.TrimSpace(vaultPath) == "" {
		return cfg
	}
	resolved, err := resolveTuskerConfig(vaultPath)
	if err != nil {
		return cfg
	}
	for key, target := range map[string]*int{
		"lifecycle.dormant_days":      &cfg.DormantDays,
		"lifecycle.archive_days":      &cfg.ArchiveDays,
		"lifecycle.still_wanted_days": &cfg.StillWantedDays,
		"lifecycle.active_hours":      &cfg.ActiveHours,
	} {
		if value, ok := lookupConfigValue(resolved.Raw, key); ok {
			if days := atoiSafe(strings.TrimSpace(fmt.Sprint(value))); days > 0 {
				*target = days
			}
		}
	}
	return cfg
}

func (cfg lifecycleConfig) dormantAfter() time.Duration {
	return time.Duration(cfg.DormantDays) * 24 * time.Hour
}

func (cfg lifecycleConfig) archiveAfter() time.Duration {
	return time.Duration(cfg.ArchiveDays) * 24 * time.Hour
}

func (cfg lifecycleConfig) stillWantedAfter() time.Duration {
	return time.Duration(cfg.StillWantedDays) * 24 * time.Hour
}

// lifecycleTouchFields are the timestamps a write to a task sets.
var lifecycleTouchFields = []string{"updated_at", "closed_at", "started_at", "discarded_at", "parked_at", "accepted_at", "created_at", "updated", "created"}

// taskLastTouched is the newest write timestamp on a task (or wave).
func taskLastTouched(data map[string]any) (time.Time, bool) {
	var latest time.Time
	for _, field := range lifecycleTouchFields {
		if t, ok := nowParseTime(stringField(data, field)); ok && t.After(latest) {
			latest = t
		}
	}
	return latest, !latest.IsZero()
}

// taskClosedAt is when a terminal task closed: closed_at, discarded_at, or the
// last write when neither was recorded.
func taskClosedAt(data map[string]any) (time.Time, bool) {
	for _, field := range []string{"closed_at", "discarded_at", "superseded_at"} {
		if t, ok := nowParseTime(stringField(data, field)); ok {
			return t, true
		}
	}
	return taskLastTouched(data)
}

func lifecycleTerminalStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done", "closed", "cancelled", "canceled", "superseded":
		return true
	}
	return false
}

// lifecycleActiveStatus is open work that is never dormant however old it is:
// someone can pick it up, is on it, or has to look at it.
func lifecycleActiveStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ready", "rework", "review", "in_progress":
		return true
	}
	return false
}

// taskLifecycle classifies one live (not archived) task.
func taskLifecycle(data map[string]any, now time.Time, cfg lifecycleConfig) string {
	status := stringField(data, "status")
	if lifecycleTerminalStatus(status) {
		return lifecycleClosed
	}
	if lifecycleActiveStatus(status) || strings.TrimSpace(stringField(data, "owner")) != "" {
		return lifecycleActive
	}
	touched, ok := taskLastTouched(data)
	if !ok || now.Sub(touched) < cfg.dormantAfter() {
		return lifecycleActive
	}
	return lifecycleDormant
}

func taskDormant(data map[string]any, now time.Time, cfg lifecycleConfig) bool {
	return taskLifecycle(data, now, cfg) == lifecycleDormant
}

// taskStillWanted is an open task nobody touched for still_wanted_days: a
// candidate for the `tusker tidy` decision list.
func taskStillWanted(data map[string]any, now time.Time, cfg lifecycleConfig) bool {
	if lifecycleTerminalStatus(stringField(data, "status")) || strings.TrimSpace(stringField(data, "owner")) != "" ||
		strings.EqualFold(stringField(data, "status"), "in_progress") {
		return false
	}
	touched, ok := taskLastTouched(data)
	return ok && now.Sub(touched) >= cfg.stillWantedAfter()
}

// waveMemberIDs is a wave's members list plus any task whose wave field names
// it.
func waveMemberIDs(wave Note, tasks []Note) []string {
	waveID := stringField(wave.Data, "id")
	ids := normalizeList(wave.Data["members"])
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	for _, task := range tasks {
		id := stringField(task.Data, "id")
		if id != "" && !seen[id] && strings.EqualFold(stringField(task.Data, "wave"), waveID) {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// waveLastTouched is the newest write to any of the wave's member tasks; a
// wave with no live members falls back to its own timestamps.
func waveLastTouched(wave Note, tasksByID map[string]Note) (time.Time, bool) {
	var latest time.Time
	for _, id := range normalizeList(wave.Data["members"]) {
		if task, ok := tasksByID[id]; ok {
			if t, ok := taskLastTouched(task.Data); ok && t.After(latest) {
				latest = t
			}
		}
	}
	if latest.IsZero() {
		return taskLastTouched(wave.Data)
	}
	return latest, true
}

func waveTerminalStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "landed", "closed", "cancelled", "discarded":
		return true
	}
	return false
}

// waveDormant: an unfinished wave none of whose tasks was touched within
// dormant_days. A landed or cancelled wave is closed, not dormant.
func waveDormant(wave Note, tasksByID map[string]Note, now time.Time, cfg lifecycleConfig) bool {
	if waveTerminalStatus(stringField(wave.Data, "status")) {
		return false
	}
	for _, id := range normalizeList(wave.Data["members"]) {
		if task, ok := tasksByID[id]; ok && strings.TrimSpace(stringField(task.Data, "owner")) != "" && !lifecycleTerminalStatus(stringField(task.Data, "status")) {
			return false
		}
	}
	touched, ok := waveLastTouched(wave, tasksByID)
	return ok && now.Sub(touched) >= cfg.dormantAfter()
}

func formatTouched(t time.Time, ok bool) string {
	if !ok {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// dormantFooter is the one line that stands for every hidden dormant task.
func dormantFooter(n int, cfg lifecycleConfig, flag string) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d dormant (open, untouched %d+ days): %s lists them", n, cfg.DormantDays, flag)
}
