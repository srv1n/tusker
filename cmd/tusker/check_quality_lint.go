package main

import (
	"fmt"
	"strings"
)

// Task quality warnings: checks that cannot fail when the feature breaks, and
// tasks too big to verify as one. They only warn; `new`, `edit` and `done`
// never refuse on them.

const (
	taskBodyLineWarnLimit       = 80
	taskAcceptanceRowsWarnLimit = 8
)

// taskQualityWarnings returns at most two lines: hollow checks, then size.
func taskQualityWarnings(body string) []string {
	var warnings []string
	var hollow []string
	seen := map[string]bool{}
	for _, row := range parseV7VerificationRows(body) {
		command, ok := strings.CutPrefix(strings.TrimSpace(row.Check), "command:")
		if !ok {
			continue
		}
		reason := hollowCheckReason(strings.TrimSpace(command))
		if reason == "" || seen[row.CoverText+reason] {
			continue
		}
		seen[row.CoverText+reason] = true
		hollow = append(hollow, row.CoverText+" ("+reason+")")
	}
	if len(hollow) > 0 {
		warnings = append(warnings, "hollow checks: "+strings.Join(hollow, ", ")+"; a check must fail when the feature breaks (a test, a Make target, a query with an expected result)")
	}
	lines := 0
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	rows := len(v7AcceptanceIDs(body))
	if lines > taskBodyLineWarnLimit || rows > taskAcceptanceRowsWarnLimit {
		warnings = append(warnings, fmt.Sprintf("the body is %d lines with %d acceptance rows (limits ~%d and ~%d); split the task", lines, rows, taskBodyLineWarnLimit, taskAcceptanceRowsWarnLimit))
	}
	return warnings
}

// hollowCheckReason names why a shell check passes whether or not the feature
// works, or returns "". A command is hollow when `|| true` swallows its
// failure, or when every step is hollow: a file-existence test, an echo, or a
// grep over docs, Markdown or logs.
func hollowCheckReason(command string) string {
	segments, operators := splitShellList(command)
	reason, real := "", false
	for i, segment := range segments {
		why := hollowSegmentReason(segment)
		if i > 0 && operators[i-1] == "||" && (why == "true or echo" || strings.TrimSpace(segment) == "exit 0") {
			return "`|| true` always passes"
		}
		switch why {
		case "":
			real = true
		case "neutral":
		default:
			if reason == "" {
				reason = why
			}
		}
	}
	if real {
		return ""
	}
	return reason
}

// hollowSegmentReason classifies one simple command by its first pipeline
// stage: "" when it can exercise behaviour, "neutral" for cd and the like.
func hollowSegmentReason(segment string) string {
	stage := segment
	if pipes := splitShellPipes(segment); len(pipes) > 0 {
		stage = pipes[0]
	}
	fields, err := shellLikeFields(stage)
	if err != nil {
		fields = strings.Fields(stage)
	}
	for len(fields) > 0 && (fields[0] == "env" || (strings.Contains(fields[0], "=") && !strings.HasPrefix(fields[0], "-"))) {
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return "neutral"
	}
	args := fields[1:]
	switch fields[0] {
	case "cd", "export", "set", "source", ".", "pushd", "popd":
		return "neutral"
	case "true", ":", "echo", "printf":
		return "true or echo"
	case "test", "[", "[[":
		for _, arg := range args {
			switch arg {
			case "-f", "-e", "-d", "-s", "-r", "-x", "-L":
				return "test -f"
			}
		}
		return ""
	case "ls", "stat":
		return "ls"
	case "grep", "egrep", "fgrep", "rg", "ag", "cat", "head", "tail":
		for _, arg := range args {
			if !strings.HasPrefix(arg, "-") && hollowGrepTarget(arg) {
				return "grep of a doc or log"
			}
		}
		if fields[0] == "cat" {
			return "ls"
		}
	}
	return ""
}

func hollowGrepTarget(path string) bool {
	lower := strings.ToLower(path)
	if lower == "docs" || strings.HasPrefix(lower, "docs/") || strings.Contains(lower, "/docs/") {
		return true
	}
	for _, marker := range []string{".md", ".log", "scratch/", ".tusker/", "logs/", "build-log", "evidence/"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// splitShellList splits on &&, ||, ; and newlines outside quotes; operators[i]
// joins segments i and i+1.
func splitShellList(command string) (segments, operators []string) {
	var current strings.Builder
	var quote rune
	runes := []rune(command)
	flush := func(op string) {
		segments = append(segments, strings.TrimSpace(current.String()))
		current.Reset()
		if op != "" {
			operators = append(operators, op)
		}
	}
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else if r == '\\' && quote == '"' && i+1 < len(runes) {
				current.WriteRune(r)
				i++
				r = runes[i]
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '\\' && i+1 < len(runes):
			current.WriteRune(r)
			i++
			r = runes[i]
		case (r == '&' || r == '|') && i+1 < len(runes) && runes[i+1] == r:
			flush(string([]rune{r, r}))
			i++
			continue
		case r == ';' || r == '\n':
			flush(";")
			continue
		}
		current.WriteRune(r)
	}
	flush("")
	return segments, operators
}

// splitShellPipes splits one segment on single | outside quotes.
func splitShellPipes(segment string) []string {
	var stages []string
	var current strings.Builder
	var quote rune
	for _, r := range segment {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '|':
			stages = append(stages, strings.TrimSpace(current.String()))
			current.Reset()
			continue
		}
		current.WriteRune(r)
	}
	return append(stages, strings.TrimSpace(current.String()))
}
