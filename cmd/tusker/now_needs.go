package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// "Needs you": everything waiting on a person, each with one plain line
// saying what to do. It is the Inbox (human gates, agent questions,
// permission requests, rework ping-pong and failed runs, from serveNeeds)
// plus tasks in review and open escalations. A review untouched for
// lifecycle.dormant_days, and an open (unacknowledged) escalation not seen for
// that long, are dormant: listed, never dismissed, but kept out of counts and
// behind the "N dormant" link. Counts are per task and category: three gates
// on one task are one item.

type nowNeed struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // gate question permission rework failed review escalation
	TaskID string `json:"taskId,omitempty"`
	Title  string `json:"title"`
	Epic   string `json:"epic,omitempty"`
	GateID string `json:"gateId,omitempty"`
	Need   string `json:"need"` // what the person has to do, in plain words
	Since  string `json:"since,omitempty"`
	// Category groups kinds for the Inbox tabs: action (gate, question,
	// permission, rework, failed), review, escalation.
	Category string `json:"category"`
	Dormant  bool   `json:"dormant,omitempty"`
}

func nowNeedCategory(kind string) string {
	switch kind {
	case "review", "escalation":
		return kind
	}
	return "action"
}

// nowNeedsLiveCount counts live items, one per task and category.
func nowNeedsLiveCount(needs []nowNeed) int {
	seen := map[string]bool{}
	for _, need := range needs {
		if !need.Dormant {
			seen[need.Category+"|"+firstNonEmpty(strings.ToUpper(need.TaskID), need.ID)] = true
		}
	}
	return len(seen)
}

func nowNeedString(item serveNeedItem, key string) string {
	if value, ok := item[key]; ok && value != nil {
		return strings.TrimSpace(fmt.Sprint(value))
	}
	return ""
}

func nowNeedHumanAction(item serveNeedItem) *serveHumanAction {
	switch action := item["humanAction"].(type) {
	case *serveHumanAction:
		return action
	case serveHumanAction:
		return &action
	}
	return nil
}

// nowHumanActionVerb names the kind of help a gate asks for.
func nowHumanActionVerb(rawKind, kind string) string {
	switch strings.ToLower(firstNonEmpty(rawKind, kind)) {
	case "auth", "credential", "credentials", "oauth", "account":
		return "Give access"
	case "payment", "purchase", "spend":
		return "Pay"
	case "manual_hold", "manual", "human-action":
		return "Do by hand"
	case "decision", "decide", "approve", "approval":
		return "Decide"
	case "clarify", "question":
		return "Answer"
	case "provision":
		return "Provide"
	case "approve-spec":
		return "Approve the spec"
	case "permission":
		return "Allow or refuse"
	}
	return "Act"
}

// nowNeedFromServe turns one Inbox item into a plain line.
func nowNeedFromServe(item serveNeedItem, closed map[string]bool) nowNeed {
	need := nowNeed{
		ID: nowNeedString(item, "id"), Kind: nowNeedString(item, "kind"), TaskID: nowNeedString(item, "taskId"),
		Title: nowNeedString(item, "taskTitle"), GateID: nowNeedString(item, "gateId"), Since: nowNeedString(item, "since"),
	}
	action := nowNeedHumanAction(item)
	text := ""
	switch need.Kind {
	case "question":
		text = "Answer the agent: " + firstNonEmpty(nowNeedString(item, "body"), "it asked a question")
	case "permission":
		reason := ""
		if action != nil {
			reason = action.Action
		}
		text = "Allow or refuse: " + firstNonEmpty(reason, "an agent asked for a permission")
	case "failed":
		need.Kind = "failed"
		text = "Its run failed and stopped retrying: retry it or drop it"
	case "review":
		need.Kind = "rework"
		text = "Bounced back from review twice or more: decide what it needs"
	default:
		need.Kind = "gate"
		raw, body := "", ""
		if action != nil {
			raw, body = action.RawKind, action.Action
		}
		body = firstNonEmpty(body, nowNeedString(item, "question"), nowNeedString(item, "ask"), nowNeedString(item, "specTitle"))
		text = nowHumanActionVerb(raw, nowNeedString(item, "kind")) + ": " + firstNonEmpty(body, "see the gate")
		if closed[strings.ToUpper(need.TaskID)] && need.GateID != "" {
			text = fmt.Sprintf("Task is done but gate %s is still open: satisfy or waive it", need.GateID)
		}
	}
	need.Need = text
	return need
}

// nowReviewNeed is a task in review: someone checks the proof and accepts it
// or sends it back.
func nowReviewNeed(task Note) nowNeed {
	id := stringField(task.Data, "id")
	text := "Check the proof, then accept it or send it back"
	if rows := serveAcceptanceRows(task); len(rows) > 0 {
		missing := 0
		for _, row := range rows {
			if !strings.EqualFold(row.Proof, "pass") {
				missing++
			}
		}
		if missing > 0 {
			text = fmt.Sprintf("%d of %d acceptance rows have no passing proof: check them, then accept or send it back", missing, len(rows))
		}
	}
	return nowNeed{ID: "need-review-" + id, Kind: "review", TaskID: id, Title: stringField(task.Data, "title"), Need: text,
		Since: firstNonEmpty(stringField(task.Data, "updated_at"), stringField(task.Data, "created_at"))}
}

func nowEscalationNeed(note Note) nowNeed {
	id := stringField(note.Data, "id")
	severity := firstNonEmpty(stringField(note.Data, "severity"), "P2")
	description := firstNonEmpty(stringField(note.Data, "description"), stringField(note.Data, "reason"), "open escalation")
	return nowNeed{ID: "need-escalation-" + id, Kind: "escalation", TaskID: stringField(note.Data, "task"), Title: id + " · " + severity + " escalation",
		Need: "Look into it, then resolve or dismiss it: " + description, Since: firstNonEmpty(stringField(note.Data, "last_seen_at"), stringField(note.Data, "created_at"))}
}

func nowEscalationOpen(note Note) bool {
	return strings.EqualFold(stringField(note.Data, "status"), escalationStatusOpen)
}

// buildNowNeeds lists everything waiting on a person: the Inbox items first
// (they block work), then reviews, then escalations (most severe first).
func buildNowNeeds(in nowInput) []nowNeed {
	dormantAfter := in.lifecycle().dormantAfter()
	old := func(t time.Time, ok bool) bool { return ok && in.Now.Sub(t) >= dormantAfter }
	closed := map[string]bool{}
	epicOf := map[string]string{}
	for _, task := range in.Tasks {
		id := strings.ToUpper(stringField(task.Data, "id"))
		closed[id] = nowTaskClosed(nowRawStatus(task))
		epicOf[id] = strings.ToUpper(firstNonEmpty(wikiTarget(task.Data["epic"]), v7EpicFromTaskID(id)))
	}
	out := []nowNeed{}
	listed := map[string]bool{}
	if in.ServeNeeds != nil {
		for _, item := range in.ServeNeeds {
			need := nowNeedFromServe(item, closed)
			out = append(out, need)
			listed[need.Kind+":"+strings.ToUpper(need.TaskID)] = true
		}
	} else {
		for _, gate := range in.Gates {
			if !strings.EqualFold(stringField(gate.Data, "status"), "open") || !serveHumanOwner(stringField(gate.Data, "owner")) {
				continue
			}
			gateID := stringField(gate.Data, "id")
			task := firstNonEmpty(wikiTarget(firstString(normalizeList(gate.Data["blocks"]))), wikiTarget(gate.Data["task"]))
			body := firstNonEmpty(stringField(gate.Data, "action"), stringField(gate.Data, "question"), stringField(gate.Data, "ask"), stringField(gate.Data, "title"))
			text := nowHumanActionVerb(stringField(gate.Data, "gate_kind"), "") + ": " + firstNonEmpty(body, "see the gate")
			if closed[strings.ToUpper(task)] {
				text = fmt.Sprintf("Task is done but gate %s is still open: satisfy or waive it", gateID)
			}
			out = append(out, nowNeed{ID: "need-gate-" + gateID, Kind: "gate", TaskID: task, GateID: gateID, Title: firstNonEmpty(stringField(gate.Data, "title"), gateID), Need: text,
				Since: stringField(gate.Data, "created_at")})
		}
	}
	var reviews []nowNeed
	for _, task := range in.Tasks {
		if nowRawStatus(task) != "review" {
			continue
		}
		if listed["rework:"+strings.ToUpper(stringField(task.Data, "id"))] {
			continue
		}
		need := nowReviewNeed(task)
		need.Dormant = old(taskLastTouched(task.Data))
		reviews = append(reviews, need)
	}
	sort.SliceStable(reviews, func(i, j int) bool { return reviews[i].Since > reviews[j].Since })
	out = append(out, reviews...)
	var escalations []Note
	for _, note := range in.Escalations {
		if nowEscalationOpen(note) {
			escalations = append(escalations, note)
		}
	}
	sort.SliceStable(escalations, func(i, j int) bool {
		a, b := stringField(escalations[i].Data, "severity"), stringField(escalations[j].Data, "severity")
		if a != b {
			return a < b
		}
		return stringField(escalations[i].Data, "id") < stringField(escalations[j].Data, "id")
	})
	for _, note := range escalations {
		need := nowEscalationNeed(note)
		need.Dormant = old(nowParseTime(firstNonEmpty(stringField(note.Data, "last_seen_at"), stringField(note.Data, "created_at"))))
		out = append(out, need)
	}
	for i := range out {
		out[i].Category = nowNeedCategory(out[i].Kind)
		if out[i].Epic == "" && out[i].TaskID != "" {
			out[i].Epic = epicOf[strings.ToUpper(out[i].TaskID)]
		}
	}
	return out
}

// snapshotNeedsYou is the "needs you" list of a cached snapshot, for counts
// (the sidebar's Inbox badge) that must agree with the Inbox itself.
func snapshotNeedsYou(snap serveSnapshot, now time.Time) []nowNeed {
	return buildNowNeeds(nowInput{Now: now, Tasks: snap.tasks, Gates: snap.gates, ServeNeeds: append([]serveNeedItem{}, snap.needs...), Escalations: snap.escalations,
		Lifecycle: loadLifecycleConfig(snap.project.VaultRoot)})
}

func firstString(values []string) string {
	if len(values) > 0 {
		return values[0]
	}
	return ""
}
