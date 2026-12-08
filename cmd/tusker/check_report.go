package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// checkCollector gathers the findings of every `tusker check` step in text
// mode, so the report can lead with the verdict, show errors before warnings
// and print one line per warning code. Handlers route their issue lists
// through reportIssues; with no collector active they print as before.
type checkCollector struct {
	step          string
	errs, warns   []Issue
	seen          map[string]bool
	stale, long   []string
	docsLinted    bool
	staged        bool
	baselined     int
	baselinedMore int
	baselineClean int
}

var activeCheckCollector *checkCollector

func (c *checkCollector) add(level string, found Issue) {
	key := level + "\x00" + found.Code + "\x00" + found.Path + "\x00" + found.Message
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	if level == "error" {
		c.errs = append(c.errs, found)
	} else {
		c.warns = append(c.warns, found)
	}
}

// reportIssues prints the Warnings/Errors lists the validators share, or
// hands them to the active check collector.
func reportIssues(errs, warns []Issue) {
	if c := activeCheckCollector; c != nil {
		for _, w := range warns {
			c.add("warning", w)
		}
		for _, e := range errs {
			c.add("error", e)
		}
		return
	}
	if len(warns) > 0 {
		fmt.Println("Warnings:")
		for _, warning := range warns {
			fmt.Printf("- %s\n", formatIssue(warning))
		}
	}
	if len(errs) > 0 {
		fmt.Println("Errors:")
		for _, current := range errs {
			fmt.Printf("- %s\n", formatIssue(current))
		}
	}
}

var fullSHAPattern = regexp.MustCompile(`\b[0-9a-f]{40}\b`)

// shortSHAs shortens every 40-hex commit id in text to 8 characters.
func shortSHAs(text string) string {
	return fullSHAPattern.ReplaceAllStringFunc(text, func(sha string) string { return sha[:8] })
}

func clipLine(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len([]rune(text)) <= limit {
		return text
	}
	return string([]rune(text)[:limit-1]) + "…"
}

type warnGroup struct {
	code   string
	issues []Issue
}

func groupWarnings(warns []Issue) []warnGroup {
	index := map[string]int{}
	var groups []warnGroup
	for _, w := range warns {
		i, ok := index[w.Code]
		if !ok {
			i = len(groups)
			index[w.Code] = i
			groups = append(groups, warnGroup{code: w.Code})
		}
		groups[i].issues = append(groups[i].issues, w)
	}
	sort.SliceStable(groups, func(a, b int) bool {
		if len(groups[a].issues) != len(groups[b].issues) {
			return len(groups[a].issues) > len(groups[b].issues)
		}
		return groups[a].code < groups[b].code
	})
	return groups
}

// printCheckReport is the text report: verdict line, errors, one line per
// warning code, then a pointer to the instances. The names of failing parts
// and any raw output of failed steps follow the errors.
func printCheckReport(c *checkCollector, args Args, worst int, failedParts []string, rawFailures []string) {
	verbose := args.Bool("verbose")
	code := ""
	if raw := strings.TrimSpace(args.String("code")); raw != "" && raw != "true" {
		code = raw
	}
	groups := groupWarnings(c.warns)
	parts := []string{fmt.Sprintf("%d error%s", len(c.errs), plural(len(c.errs)))}
	if len(c.warns) > 0 {
		parts = append(parts, fmt.Sprintf("%d warning%s in %d code%s", len(c.warns), plural(len(c.warns)), len(groups), plural(len(groups))))
	}
	if c.docsLinted {
		if !c.staged && len(c.stale) > 0 {
			stale := fmt.Sprintf("%d stale doc%s", len(c.stale), plural(len(c.stale)))
			if !args.Bool("stale") && !args.Bool("strict") {
				stale += " (tusker check --only docs --stale)"
			}
			parts = append(parts, stale)
		}
		if len(c.long) > 0 {
			parts = append(parts, fmt.Sprintf("%d long doc%s", len(c.long), plural(len(c.long))))
		}
		if c.baselined > 0 {
			parts = append(parts, fmt.Sprintf("%d baselined doc file%s (%d issues)", c.baselined, plural(c.baselined), c.baselinedMore))
		}
		if c.baselineClean > 0 {
			parts = append(parts, fmt.Sprintf("%d baseline entr%s now clean (--update-baseline)", c.baselineClean, map[bool]string{true: "y", false: "ies"}[c.baselineClean == 1]))
		}
	}
	verdict := "ok"
	if worst != 0 {
		verdict = "FAIL"
		if len(failedParts) > 0 {
			verdict += " (" + strings.Join(failedParts, ", ") + ")"
		}
	}
	fmt.Printf("check: %s: %s\n", verdict, strings.Join(parts, ", "))
	for _, e := range c.errs {
		fmt.Println(formatIssue(e))
	}
	for _, raw := range rawFailures {
		fmt.Println(raw)
	}
	listStale := args.Bool("stale") || (args.Bool("strict") && len(c.stale) > 0)
	if listStale {
		for _, line := range c.stale {
			fmt.Println("stale: " + line)
		}
		for _, line := range c.long {
			fmt.Println("long: " + line)
		}
	}
	for _, g := range groups {
		if code != "" && !strings.EqualFold(code, g.code) {
			continue
		}
		if verbose || code != "" {
			fmt.Printf("%s ×%d\n", g.code, len(g.issues))
			for _, w := range g.issues {
				fmt.Printf("  %s\n", formatIssue(w))
			}
			continue
		}
		if len(g.issues) == 1 {
			fmt.Println("warning " + clipLine(formatIssue(g.issues[0]), 180))
			continue
		}
		note := g.issues[0].Hint
		if note == "" {
			note = g.issues[0].Message
		}
		fmt.Printf("%s ×%d  %s\n", g.code, len(g.issues), clipLine(note, 100))
	}
	if code != "" && len(groups) > 0 {
		found := false
		for _, g := range groups {
			found = found || strings.EqualFold(code, g.code)
		}
		if !found {
			fmt.Printf("no warnings with code %s\n", code)
		}
	}
	var next []string
	for _, g := range groups {
		if len(g.issues) > 1 && !verbose && code == "" {
			next = append(next, "--code <CODE> or --verbose lists the warnings")
			break
		}
	}
	if len(next) > 0 {
		fmt.Println("more: tusker check " + strings.Join(next, "; "))
	}
}
