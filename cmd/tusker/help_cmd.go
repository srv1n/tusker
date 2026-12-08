package main

import (
	"fmt"
	"sort"
	"strings"

	"tusker/internal/v7schema"
)

// Help has three depths. `tusker help` is a short verb-first index. `tusker
// <command> --help` (or `help <command>`) is that command only: usage with the
// allowed values, one example, about 300 tokens. `--full` adds the use/avoid
// notes and the long reference. `help --all` lists every command, including
// daemon, runs and models, and `help <group>` lists one group.

const helpIndex = `Tusker - repo-local work tracking. A task has acceptance rows and checks; a gate holds a step only a person can do; durable knowledge is docs under docs/system.
One command's flags and an example: tusker <command> --help. A group: tusker help <setup|find|author|work|docs|deliver|maintain>. Daemon, runs, models: tusker help --all.

pick      tusker list --next                     the top pickable task
list      tusker list tasks [--epic E] [--status s]   ready, review and rework by priority; tusker list = epics
now       tusker now                             active epics and waves, what runs, what needs you
read      tusker show <ID> [<ID>...]             a whole task ticket, wave, gate, message or doc
          tusker show <doc> --outline|--section <heading>   headings with line numbers, or one section
docs      tusker docs find <terms>               search docs/system: path:line, read_when, best line
          tusker docs tree [--domain d]          how the docs are organised
create    tusker new task --title <t> --work-level light|standard|demanding --body-file <f> [--epic E]
          tusker new epic|decision|wave|batch|doc ...      tusker new <kind> --help
gate      tusker new gate --blocks <ID> --kind <k> --owner human:<n> --action <t> --verification <t>
change    tusker edit <ID> [--title t|--body-file f|--verify row|--status s|--dependencies ids]
start     tusker start <ID> --by <actor>
close     tusker done <ID>... --by <actor>       records the checks you ran; closes at your HEAD
review    tusker review <ID> --verdict pass|changes_requested --summary <t>
cancel    tusker stop <ID> --cancel --reason <t>    (--failed: back to rework; neither: release)
ask       tusker message ask --body <t> [--severity P0|P1|P2] [--task <ID>]
health    tusker check [--only setup|validate|skills|docs] [--fix] [--strict]
feedback  tusker feedback add ...                friction with Tusker itself
setup     tusker init --yes | install --repo . | hooks install | vault | config <key> | version
`

// printHelp is `tusker help`: the index, or with all every command by group.
func printHelp(all bool) {
	if !all {
		fmt.Print(helpIndex)
		return
	}
	fmt.Println("Every command by group. One command: tusker <command> --help. Global: --vault <path>, --json.")
	for _, g := range cliGroups {
		var rows []*cliCommand
		for i := range cliCommands {
			if cliCommands[i].Group == g.Name {
				rows = append(rows, &cliCommands[i])
			}
		}
		if len(rows) == 0 {
			continue
		}
		fmt.Printf("\n%s: %s\n", g.Name, g.About)
		for _, c := range rows {
			fmt.Printf("  tusker %-26s %s\n", c.Name, c.Summary)
		}
	}
}

func isHelpGroup(name string) bool {
	for _, g := range cliGroups {
		if g.Name == name {
			return true
		}
	}
	return false
}

func printGroupHelp(name string) bool {
	for _, g := range cliGroups {
		if g.Name != name {
			continue
		}
		fmt.Printf("%s: %s\n", g.Name, g.About)
		for i := range cliCommands {
			if cliCommands[i].Group == name {
				fmt.Printf("  tusker %-26s %s\n", cliCommands[i].Name, cliCommands[i].Summary)
			}
		}
		fmt.Println("One command: tusker <command> --help")
		return true
	}
	return false
}

// helpKindScoped names the commands whose first positional is a record kind
// with its own help (`new gate --help`).
var helpKindScoped = map[string]bool{"new": true}

// printHelpFor routes `help <target>` and `<target> --help`: a command, a
// command plus its record kind, a command family, or a group.
func printHelpFor(target string, full bool) bool {
	target = strings.TrimSpace(strings.TrimPrefix(target, "tusker "))
	if full {
		return printCommandHelpFull(target)
	}
	if lookupCommand(target) == nil && isHelpGroup(target) {
		return printGroupHelp(target)
	}
	return printCommandHelp(target)
}

// printCommandHelp is the compact, command-scoped help. It never opens a
// vault or writes state.
func printCommandHelp(name string) bool {
	name = strings.TrimSpace(strings.TrimPrefix(name, "tusker "))
	if c := lookupCommand(name); c != nil {
		printCompact(c)
		return true
	}
	if words := strings.Fields(name); len(words) == 2 && helpKindScoped[words[0]] {
		if c := lookupCommand(words[0]); c != nil {
			return printKindHelp(c, words[1])
		}
	}
	if children := commandChildren(name); len(children) > 0 {
		if isHelpGroup(name) {
			return printGroupHelp(name)
		}
		fmt.Printf("tusker %s: %d subcommands. Each: tusker %s <subcommand> --help\n", name, len(children), name)
		for _, child := range children {
			fmt.Printf("  tusker %-26s %s\n", child.Name, child.Summary)
		}
		return true
	}
	return false
}

// printCommandHelpFull is the whole reference: use/avoid notes, usage, and
// the long reference text for the command and its subcommands.
func printCommandHelpFull(name string) bool {
	name = strings.TrimSpace(strings.TrimPrefix(name, "tusker "))
	if words := strings.Fields(name); len(words) == 2 && lookupCommand(name) == nil && helpKindScoped[words[0]] {
		name = words[0]
	}
	c, children := lookupCommand(name), commandChildren(name)
	if c == nil && len(children) == 0 {
		return false
	}
	var all []*cliCommand
	if c != nil {
		printCommandBlock(c, true)
		all = append(all, c)
	}
	if len(children) > 0 {
		if c != nil {
			fmt.Println()
		}
		fmt.Printf("tusker %s has %d subcommands. Detail: tusker help %s <subcommand>\n\n", name, len(children), name)
		for _, child := range children {
			printCommandBlock(child, false)
			fmt.Println()
		}
		all = append(all, children...)
	}
	printRefs(all)
	return true
}

func printCompact(c *cliCommand) {
	fmt.Printf("tusker %s — %s\n", c.Name, c.Summary)
	if lines := compactUsage(c); len(lines) > 0 {
		fmt.Println("usage:")
		for _, line := range lines {
			fmt.Println("  " + line)
		}
	}
	if children := commandChildren(c.Name); len(children) > 0 {
		names := make([]string, 0, len(children))
		for _, child := range children {
			names = append(names, strings.TrimPrefix(child.Name, c.Name+" "))
		}
		fmt.Printf("subcommands: %s (tusker %s <subcommand> --help)\n", strings.Join(names, ", "), c.Name)
	}
	if example := helpExamples[c.Name]; example != "" {
		fmt.Println("example:")
		fmt.Println("  " + example)
	}
	fmt.Printf("more: tusker help %s --full\n", c.Name)
}

// compactUsage is the command's usage lines: the table's Usage, or, for a
// command that only has a long reference, the usage lines found in it.
func compactUsage(c *cliCommand) []string {
	if strings.TrimSpace(c.Usage) != "" {
		return strings.Split(strings.TrimSpace(c.Usage), "\n")
	}
	if c.Ref == nil {
		return nil
	}
	out := captureCheckStdout(c.Ref)
	var lines []string
	for _, raw := range strings.Split(string(out), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "Example") {
			break
		}
		if strings.HasPrefix(line, "tusker "+c.Name+" ") || line == "tusker "+c.Name {
			lines = append(lines, clipLine(line, 220))
		}
		if len(lines) == 8 {
			break
		}
	}
	return lines
}

// printKindHelp is `new <kind> --help`: only that kind's usage line, its
// required flags and allowed values, and one example.
func printKindHelp(c *cliCommand, kind string) bool {
	prefix := "tusker " + c.Name + " " + kind
	var lines []string
	for _, line := range strings.Split(c.Usage, "\n") {
		if strings.HasPrefix(line, prefix+" ") || line == prefix {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		var kinds []string
		for _, line := range strings.Split(c.Usage, "\n") {
			if f := strings.Fields(line); len(f) >= 3 && f[0] == "tusker" && f[1] == c.Name {
				kinds = append(kinds, f[2])
			}
		}
		fmt.Printf("tusker %s: unknown kind %q (valid: %s)\n", c.Name, kind, strings.Join(kinds, ", "))
		return true
	}
	fmt.Printf("tusker %s %s\nusage:\n", c.Name, kind)
	for _, line := range lines {
		fmt.Println("  " + line)
	}
	for _, note := range newKindNotes(kind) {
		fmt.Println(note)
	}
	if example := helpExamples[c.Name+" "+kind]; example != "" {
		fmt.Println("example:")
		fmt.Println("  " + example)
	}
	fmt.Printf("more: tusker help %s --full\n", c.Name)
	return true
}

func newKindNotes(kind string) []string {
	switch kind {
	case "gate":
		kinds := make([]string, 0, len(v7schema.GateKinds))
		for k := range v7schema.GateKinds {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		return []string{
			"--kind: " + strings.Join(kinds, " | "),
			"--owner human:<name> (a person) or an agent address; a blocking human gate also needs --why-agent-cannot <why an agent cannot do it>; kind decision needs --suggestion <your recommendation>",
			"A gate holds only a step a person must do (credentials, payment, account access, a destructive external action); review and checks are not gates.",
		}
	case "task":
		return []string{"--body-file needs ## Acceptance (ID | Requirement) and ## Verification (Covers | Check | Result) tables; a Check starts with `command:`, `manual proof:` or `ledger:`. Without --epic the task is TSK-T-xxxx."}
	case "doc":
		return []string{"--kind doc|decision|proposal|evidence; a decision adds --decided-by, evidence adds --question and --verdict. Domains and topics: .tusker/docs.yaml."}
	}
	return nil
}

// helpExamples is one runnable example per command that agents reach for.
var helpExamples = map[string]string{
	"list":        "tusker list tasks --epic DPR --status backlog --limit 40",
	"show":        "tusker show DPR-T-0017",
	"new":         `tusker new task --epic DPR --title "Rotate area keys" --work-level standard --body-file task.md`,
	"new task":    `tusker new task --epic DPR --title "Rotate area keys" --work-level standard --body-file task.md --owned-paths crates/keys`,
	"new epic":    `tusker new epic --acronym DPR --title "Desktop parity" --summary "One engine on both hosts"`,
	"new gate":    `tusker new gate --blocks DPR-T-0017 --kind auth --owner human:sarav --action "Add the R2 token to the box" --verification "check-r2 prints ok" --why-agent-cannot "needs the Cloudflare account"`,
	"new doc":     `tusker new doc area-keys --kind doc --domain engineering --topics security --read-when "Changing key handling" --skip-when "Anything else"`,
	"edit":        `tusker edit DPR-T-0017 --status ready --by agent:codex`,
	"start":       "tusker start DPR-T-0017 --by agent:codex",
	"done":        "tusker done DPR-T-0017 --by agent:codex",
	"review":      `tusker review DPR-T-0017 --verdict changes_requested --summary "A2 has no failing case" --by reviewer:codex`,
	"stop":        `tusker stop DPR-T-0017 --cancel --reason "Superseded by DPR-T-0030" --by agent:codex`,
	"check":       "tusker check --only docs",
	"now":         "tusker now DPR",
	"docs find":   "tusker docs find lance index promote --domain knowledge-indexing --limit 5",
	"docs tree":   "tusker docs tree --domain engineering",
	"docs map":    "tusker docs map --staged",
	"init":        "tusker init --yes",
	"install":     "tusker install --repo .",
	"message ask": `tusker message ask --task DPR-T-0017 --severity P1 --body "Which bucket does the test use?"`,
}
