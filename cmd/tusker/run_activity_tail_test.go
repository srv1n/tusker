package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunActivityTailSharesByteBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	data := "{\"seq\":1}\n{\"seq\":2}\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	budget := int64(2 * len(data))
	first := runActivityTailWithBudget(path, &budget, 1)
	if len(first) != 1 || first[0]["seq"] != float64(2) || budget != int64(len(data)) {
		t.Fatalf("first tail = %#v, remaining budget = %d", first, budget)
	}
	second := runActivityTailWithBudget(path, &budget, 2)
	if len(second) != 2 || budget != 0 {
		t.Fatalf("second tail = %#v, remaining budget = %d", second, budget)
	}
	if got := runActivityTailWithBudget(path, &budget, 2); len(got) != 0 {
		t.Fatalf("exhausted budget returned %#v", got)
	}
	budget = int64(len(data) / 2)
	if got := runActivityTailWithBudget(path, &budget, 2); len(got) != 1 || got[0]["kind"] != "truncated" || budget != 0 {
		t.Fatalf("window without a complete left boundary = %#v, budget=%d", got, budget)
	}
}

func TestRunActivityTailMalformedRecordsCountTowardLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte("{\"seq\":1}\ninvalid\n{\"seq\":2}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	budget := int64(8 << 20)
	events := runActivityTailWithBudget(path, &budget, 2)
	if len(events) != 1 || events[0]["seq"] != float64(2) {
		t.Fatalf("malformed records widened the tail = %#v", events)
	}
}
