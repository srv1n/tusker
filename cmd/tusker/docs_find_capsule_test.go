package main

import (
	"encoding/json"
	"strings"
	"testing"

	"tusker/internal/docgraph"
)

func TestDocsFindOutputIncludesDiscoveryGuidance(t *testing.T) {
	result := docgraph.FindResult{
		Query: "latency",
		Matches: []docgraph.Match{{
			Path:        "docs/system/storage.md",
			Subject:     "storage",
			Description: "Storage",
			ReadWhen:    "latency cost tradeoff",
			SkipWhen:    "only when changing the login UI",
		}},
	}

	result.Matches[0].Kind, result.Matches[0].Status = docgraph.KindDoc, "current"
	result.Matches[0].LineNumber = 42
	result.Matches[0].Line = strings.Repeat("long line ", 30)
	readable := renderDocsFind(result, nil)
	lines := strings.Split(strings.TrimSpace(readable), "\n")
	if len(lines) != 3 || lines[0] != "1 document" || lines[1] != "docs/system/storage.md:42  doc/current" {
		t.Fatalf("the first line is the hit count, then a hit is two lines, path:line then kind/status: %q", readable)
	}
	for _, want := range []string{"latency cost tradeoff", "skip: only when changing the login UI", " · > long line"} {
		if !strings.Contains(lines[2], want) {
			t.Fatalf("second line missing %q: %q", want, lines[2])
		}
	}
	if i := strings.Index(lines[2], "> "); len([]rune(lines[2][i+2:])) > 120 {
		t.Fatalf("best line exceeds 120 characters: %q", lines[2])
	}
	stock := renderDocsFind(result, map[string]bool{"only when changing the login UI": true})
	if strings.Contains(stock, "skip:") {
		t.Fatalf("a stock skip_when is not printed: %q", stock)
	}
	result.Truncated, result.TotalMatches = true, 9
	if more := renderDocsFind(result, nil); !strings.Contains(more, "+8 more: tusker docs find \"latency\" --limit 9") {
		t.Fatalf("a truncated answer names the command for the rest: %q", more)
	}
	if head := strings.SplitN(renderDocsFind(result, nil), "\n", 2)[0]; head != "9 documents" {
		t.Fatalf("the first line counts every match, not only the printed ones: %q", head)
	}
	result.Truncated = false
	result.AnyTerm = true
	if head := strings.SplitN(renderDocsFind(result, nil), "\n", 2)[0]; head != "9 documents; none holds every term, best first" {
		t.Fatalf("an any-term answer says so on the first line: %q", head)
	}
	result.AnyTerm = false

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var decoded struct {
		Matches []map[string]any `json:"Matches"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if len(decoded.Matches) != 1 {
		t.Fatalf("decoded matches = %#v", decoded.Matches)
	}
	if got := decoded.Matches[0]["read_when"]; got != "latency cost tradeoff" {
		t.Fatalf("JSON read_when = %#v", got)
	}
	if got := decoded.Matches[0]["skip_when"]; got != "only when changing the login UI" {
		t.Fatalf("JSON skip_when = %#v", got)
	}
}
