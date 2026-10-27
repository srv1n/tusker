package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
)

const runActivityTextLimit = 16 * 1024

// Activity is display-only. Select readable fields, never arbitrary provider
// metadata, prompts, reasoning, credentials, or authority-bearing receipts.
func runActivityText(text string) string {
	text = redactHookOutput(text)
	if len([]rune(text)) > runActivityTextLimit {
		return truncateRunes(text, runActivityTextLimit) + "\n[truncated]"
	}
	return text
}

type acpActivityUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ToolCallID    string          `json:"toolCallId"`
	Title         string          `json:"title"`
	Status        string          `json:"status"`
	Content       json.RawMessage `json:"content"`
	RawInput      json.RawMessage `json:"rawInput"`
	Plan          json.RawMessage `json:"entries"`
}

func acpActivity(params json.RawMessage) acpActivityUpdate {
	var envelope struct {
		Update acpActivityUpdate `json:"update"`
	}
	_ = json.Unmarshal(params, &envelope)
	return envelope.Update
}

func activityContentText(raw json.RawMessage) string {
	var block struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &block) == nil {
		if block.Type == "text" {
			return block.Text
		}
		if block.Type == "content" {
			return activityContentText(block.Content)
		}
		return ""
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var texts []string
	for _, block := range blocks {
		if text := activityContentText(block); text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, "\n")
}

// The shared budget is reduced by bytes read, so a list of runs can bound its
// total log IO as well as each tail's record count.
func runActivityTailWithBudget(path string, byteBudget *int64, recordLimit int) []map[string]any {
	if byteBudget == nil || *byteBudget <= 0 || recordLimit <= 0 {
		return nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	const chunk, recordBytes = 64 << 10, 1 << 20
	end := info.Size()
	buf := make([]byte, min(int64(chunk), end, *byteBudget))
	var events []map[string]any
	var record []byte
	records := 0
	oversized, newestPartial := false, false
	firstChunk := true
	truncated := func() {
		records++
		events = append(events, map[string]any{"kind": "truncated", "payload": map[string]any{"activity": true, "text": "[oversized raw log record truncated]"}})
	}
	finishRecord := func() {
		if oversized {
			truncated()
		} else if len(record) > 0 {
			records++
			for i, j := 0, len(record)-1; i < j; i, j = i+1, j-1 {
				record[i], record[j] = record[j], record[i]
			}
			var event map[string]any
			if json.Unmarshal(bytes.TrimSpace(record), &event) == nil {
				events = append(events, event)
			}
		}
		record = record[:0]
		oversized = false
	}
	for end > 0 && *byteBudget > 0 && records < recordLimit {
		n := min(int64(len(buf)), end, *byteBudget)
		start := end - n
		read, err := file.ReadAt(buf[:n], start)
		*byteBudget -= int64(read)
		if err != nil {
			break
		}
		if firstChunk {
			newestPartial = buf[n-1] != '\n'
		}
		for i := n - 1; i >= 0 && records < recordLimit; i-- {
			if buf[i] == '\n' {
				if newestPartial {
					newestPartial = false // the writer has not completed this record
				} else {
					finishRecord()
				}
				continue
			}
			if newestPartial || oversized {
				continue
			}
			if len(record) == recordBytes {
				record = record[:0]
				oversized = true
				continue
			}
			if len(record) == cap(record) {
				// Grow geometrically, with an exact cap, rather than repeatedly
				// prepending chunks or retaining an oversized record.
				expanded := make([]byte, len(record), min(recordBytes, max(1024, 2*cap(record))))
				copy(expanded, record)
				record = expanded
			}
			record = append(record, buf[i])
		}
		firstChunk = false
		end = start
	}
	if end == 0 && !newestPartial && records < recordLimit {
		finishRecord()
	} else if end > 0 && records < recordLimit && (oversized || records == 0) {
		truncated()
	}
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}
	return events
}

func appendRunActivity(events []serveRunEvent, event serveRunEvent) []serveRunEvent {
	if event.ID != "" {
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].ID == event.ID {
				if event.Kind == "tool_call" || event.Kind == "tool_result" {
					previous := events[i]
					event.Text = mergeRunToolText(previous.Text, event.Text)
					event.Kind = "tool_call"
				}
				// A completed tool belongs at its latest observation, even if
				// it started before the visible tail.
				events = append(events[:i], events[i+1:]...)
				break
			}
		}
	}
	return append(events, event)
}

func mergeRunToolText(previous, current string) string {
	if previous == "" || strings.Contains(current, previous) {
		return current
	}
	oldLines, newLines := strings.Split(previous, "\n"), strings.Split(current, "\n")
	if oldLines[0] != newLines[0] {
		return runActivityText(previous + "\n" + current)
	}
	merged := []string{newLines[0]}
	for _, line := range oldLines[1:] {
		if line == "" || line == "pending" || line == "in_progress" || line == "completed" || line == "failed" || line == "cancelled" || strings.Contains(current, line) {
			continue
		}
		merged = append(merged, line)
	}
	merged = append(merged, newLines[1:]...)
	return runActivityText(strings.Join(merged, "\n"))
}

// CLI output is already retained in the attempt's raw log. Project its public
// messages and tool activity at read time, including logs from existing runs.
func cliRunActivity(record map[string]any) []serveRunEvent {
	at := firstNonEmpty(stringValue(record["timestamp"]), stringValue(record["at"]), stringValue(record["ts"]))
	event := func(id, kind, text string) serveRunEvent {
		return serveRunEvent{TS: at, ID: id, Kind: kind, Text: runActivityText(text), Activity: true}
	}
	kind := stringValue(record["type"])
	if payloadType := firstNonEmpty(stringValue(record["payload_type"]), stringValue(record["record_type"])); payloadType != "" {
		if text := musePayloadText(record); text != "" {
			return []serveRunEvent{event("", "agent_message", text)}
		}
		if strings.HasPrefix(payloadType, "run.terminal.") || strings.HasPrefix(payloadType, "terminal.") {
			payload, _ := record["payload"].(map[string]any)
			if reason := stringValue(payload["reason"]); reason != "" {
				return []serveRunEvent{event("", "agent_message", reason)}
			}
		}
		return nil
	}
	switch kind {
	case "item.started", "item.updated", "item.completed":
		item, _ := record["item"].(map[string]any)
		id := stringValue(item["id"])
		if id != "" {
			id = "cli:" + id
		}
		switch stringValue(item["type"]) {
		case "error":
			result := event(id, "error", firstNonEmpty(providerErrorText(item), "Provider error"))
			result.Level = "error"
			return []serveRunEvent{result}
		case "agent_message":
			return []serveRunEvent{event(id, "agent_message", stringValue(item["text"]))}
		case "command_execution":
			text := stringValue(item["command"]) + "\n" + stringValue(item["status"])
			if code, exists := item["exit_code"]; exists && code != nil {
				text += "\nexit " + toString(code)
			}
			if output := stringValue(item["aggregated_output"]); output != "" {
				text += "\n" + output
			}
			result := event(id, "tool_call", text)
			if stringValue(item["status"]) == "failed" || intValue(item["exit_code"]) != 0 {
				result.Level = "error"
			}
			return []serveRunEvent{result}
		case "file_change":
			var paths []string
			changes, _ := item["changes"].([]any)
			for _, change := range changes {
				if change, ok := change.(map[string]any); ok {
					paths = append(paths, stringValue(change["kind"])+" "+stringValue(change["path"]))
				}
			}
			return []serveRunEvent{event(id, "file_change", strings.Join(paths, "\n"))}
		case "mcp_tool_call":
			return []serveRunEvent{event(id, "tool_call", stringValue(item["server"])+" / "+stringValue(item["tool"])+"\n"+stringValue(item["status"]))}
		}
	case "assistant", "user":
		message, _ := record["message"].(map[string]any)
		blocks, _ := message["content"].([]any)
		var events []serveRunEvent
		for _, block := range blocks {
			block, _ := block.(map[string]any)
			switch stringValue(block["type"]) {
			case "text":
				if kind == "assistant" {
					events = append(events, event("", "agent_message", stringValue(block["text"])))
				}
			case "tool_use":
				input, _ := block["input"].(map[string]any)
				text := stringValue(block["name"])
				if command := stringValue(input["command"]); command != "" {
					text += "\n" + command
				}
				events = append(events, event(cliToolActivityID(block["id"]), "tool_call", text))
			case "tool_result":
				text, ok := block["content"].(string)
				if !ok {
					raw, _ := json.Marshal(block["content"])
					text = activityContentText(raw)
				}
				result := event(cliToolActivityID(block["tool_use_id"]), "tool_result", text)
				if block["is_error"] == true {
					result.Level = "error"
					if text == "" {
						result.Text = "Tool failed"
					}
				}
				events = append(events, result)
			}
		}
		return events
	case "result":
		if record["is_error"] == true || strings.Contains(strings.ToLower(stringValue(record["subtype"])), "error") {
			result := event("", "error", firstNonEmpty(stringValue(record["result"]), providerErrorText(record), stringValue(record["subtype"]), "Run failed"))
			result.Level = "error"
			return []serveRunEvent{result}
		}
		if text := stringValue(record["result"]); text != "" {
			return []serveRunEvent{event("", "agent_message", text)}
		}
	case "turn.failed", "error":
		result := event("", "error", firstNonEmpty(providerErrorText(record), "Run failed"))
		result.Level = "error"
		return []serveRunEvent{result}
	}
	return nil
}

func providerErrorText(record map[string]any) string {
	if err, ok := record["error"].(map[string]any); ok {
		return firstNonEmpty(stringValue(err["message"]), stringValue(err["type"]))
	}
	return firstNonEmpty(stringValue(record["message"]), stringValue(record["error"]))
}

func cliToolActivityID(value any) string {
	if id := stringValue(value); id != "" {
		return "cli:tool:" + id
	}
	return ""
}

func museStringField(record map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := record[key].(string); ok {
			return value
		}
	}
	return ""
}

func musePayloadText(record map[string]any) string {
	if payload, ok := record["payload"].(map[string]any); ok {
		if text := museStringField(payload, "text", "output", "message"); text != "" {
			return text
		}
	}
	return museStringField(record, "text", "output", "message")
}
