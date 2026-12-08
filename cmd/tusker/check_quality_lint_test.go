package main

import (
	"strings"
	"testing"
)

func TestHollowCheckReason(t *testing.T) {
	cases := map[string]string{
		"test -f crates/x/src/lib.rs":                                   "test -f",
		"[ -e out.json ] && ls out":                                     "test -f",
		"grep -q 'cards travel' .tusker/scratch/DPR-T-0005/build.log":   "grep of a doc or log",
		"rg -n 'storage area' docs/system/platform/walls.md":            "grep of a doc or log",
		"cat target/build.log | grep -q PASS":                           "grep of a doc or log",
		"echo ok":                                                       "true or echo",
		"make cargo-any CARGO_ARGS='test -p x' || true":                 "`|| true` always passes",
		"cd crates/x && test -s README.md":                              "test -f",
		"make cargo-any CARGO_ARGS='test --profile iter -p x --test y'": "",
		"cargo test -p x 2>&1 | grep -q 'test result: ok'":              "",
		"python3 scripts/tests/guard.py && grep -q x docs/a.md":         "",
		"test \"$(./bin/q --count)\" = 3":                               "",
		"go test ./runner -run 'A|B'":                                   "",
	}
	for command, want := range cases {
		if got := hollowCheckReason(command); got != want {
			t.Errorf("hollowCheckReason(%q) = %q, want %q", command, got, want)
		}
	}
}

func TestTaskQualityWarningsFlagHollowChecksAndSize(t *testing.T) {
	body := "## Acceptance\n\n| ID | Outcome |\n|---|---|\n| A1 | a |\n| A2 | b |\n\n## Verification\n\n| Covers | Check | Result | Notes |\n|---|---|---|---|\n| A1 | command: test -f out.txt | pending | - |\n| A2 | command: go test ./x | pending | - |\n| A2 | manual proof: run it on the box | pending | - |\n"
	warnings := taskQualityWarnings(body)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "A1 (test -f)") || strings.Contains(warnings[0], "A2") {
		t.Fatalf("warnings = %q", warnings)
	}
	long := body + "\n## Notes\n\n" + strings.Repeat("line\n", 90)
	if warnings := taskQualityWarnings(long); len(warnings) != 2 || !strings.Contains(warnings[1], "split the task") {
		t.Fatalf("long body warnings = %q", warnings)
	}
}
