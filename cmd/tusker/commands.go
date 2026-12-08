package main

import (
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
)

// cliCommand is one row of the command table in commands_table.go. That table
// is the only list of commands: dispatch, help, unknown-command suggestions,
// capabilities, and daemon notification all read it. Add a command there and
// nowhere else.
type cliCommand struct {
	Name    string // full path as typed, e.g. "wave start"
	Group   string // one of cliGroups
	Summary string // what it does, one line
	Use     string // "Use when ..." — the situation that calls for it
	Avoid   string // "Not for ..." — the confusable neighbour and its command
	Usage   string // usage lines: flags with their allowed values, one line per form
	Ref     func() // longer reference: flags, behavior, examples (shown by --full)
	Run     func(Args) (int, error)
	Mutates bool // nudge the daemon after a successful run
	Hidden  bool // plumbing or retiring: dispatched, never listed
}

type cliGroup struct{ Name, About string }

var cliGroups = []cliGroup{
	{"setup", "install Tusker, create the repo vault, check and repair the machine"},
	{"find", "read, search, and diagnose tasks, waves, and the vault"},
	{"author", "create and edit task contracts, proof rows, gates, and waves"},
	{"start", "background runs (disabled until the daemon is rebuilt)"},
	{"work", "do a task yourself: start, done (checks close it), review, stop"},
	{"runs", "inspect background runs, executions, and messages"},
	{"deliver", "land branches and write closeouts"},
	{"docs", "project documentation, specs, and skills"},
	{"models", "runner harnesses, model profiles, and tier routing"},
	{"daemon", "the resident daemon, registered projects, and automation"},
	{"maintain", "cleanup, migration, audit, and the demo project"},
	{"internal", "plumbing and retiring commands; not for normal use"},
}

var (
	cliCommands []cliCommand
	cliIndex    map[string]*cliCommand
)

func init() {
	cliCommands = commandRows()
	cliIndex = make(map[string]*cliCommand, len(cliCommands))
	for i := range cliCommands {
		cliIndex[cliCommands[i].Name] = &cliCommands[i]
	}
}

func lookupCommand(name string) *cliCommand { return cliIndex[name] }

func commandChildren(family string) []*cliCommand {
	var out []*cliCommand
	for i := range cliCommands {
		if strings.HasPrefix(cliCommands[i].Name, family+" ") {
			out = append(out, &cliCommands[i])
		}
	}
	return out
}

// run0 adapts the common handler shape that reports only an error.
func run0(f func(Args) error) func(Args) (int, error) {
	return func(args Args) (int, error) { return 0, f(args) }
}

// runID adapts a handler that takes its record id as the first positional.
func runID(f func(Args) error) func(Args) (int, error) {
	return func(args Args) (int, error) {
		args["id"] = firstNonEmpty(args.String("id"), args.String("_pos0"))
		return 0, f(args)
	}
}

func cliCommandMutatesVault(command string) bool {
	c := lookupCommand(command)
	return c != nil && c.Mutates
}

func runInner(command string, args Args) (int, error) {
	switch command {
	case "", "help", "--help", "-h":
		target := strings.TrimPrefix(strings.Join(strings.Fields(strings.ReplaceAll(args.String("_pos"), "\n", " ")), " "), "tusker ")
		if target == "" && args.Bool("full") {
			for i := range cliCommands {
				if args.Bool("all") || !cliCommands[i].Hidden {
					printCommandBlock(&cliCommands[i], true)
				}
			}
			return 0, nil
		}
		if target == "" {
			printHelp(args.Bool("all"))
			return 0, nil
		}
		if printHelpFor(target, args.Bool("full")) {
			return 0, nil
		}
		return unknownCommand(target, args)
	case "--version":
		command = "version"
	}
	if args.Bool("help") {
		target := command
		if kind := strings.TrimSpace(args.String("_pos0")); kind != "" && lookupCommand(command) != nil && lookupCommand(command+" "+kind) == nil && helpKindScoped[command] {
			target = command + " " + kind
		}
		if printHelpFor(target, args.Bool("full")) {
			return 0, nil
		}
		return unknownCommand(command, args)
	}
	c := lookupCommand(command)
	if c == nil {
		if len(commandChildren(command)) > 0 {
			if sub := args.String("_pos0"); sub != "" {
				return unknownCommand(command+" "+sub, args)
			}
			printCommandHelp(command)
			return 0, nil
		}
		return unknownCommand(command, args)
	}
	if c.Run == nil {
		printCommandHelp(command)
		return 0, nil
	}
	return c.Run(args)
}

// removedCommands maps retired command names to what replaces them, so an
// agent working from stale instructions gets a direct answer.
var removedCommands = map[string]string{
	"claim":            "tusker start <TASK-ID> --by <agent>",
	"heartbeat":        "tusker start <TASK-ID> --by <agent> (rerunning renews your lease)",
	"release":          "tusker stop <TASK-ID> --by <agent> --reason <text>",
	"handoff":          "tusker done <TASK-ID> --by <agent>",
	"attempt":          "tusker start <TASK-ID> --by <agent>, then tusker done <TASK-ID> --by <agent>",
	"finish":           "tusker done <TASK-ID> --by <agent>",
	"adopt":            "tusker done <TASK-ID ...>|--wave <W-ID>|--since <git-ref> --by <actor>",
	"accept":           "tusker done <TASK-ID> --by human:<name>",
	"close":            "tusker done <TASK-ID> --by human:<name>",
	"discard":          "tusker stop <TASK-ID> --cancel --reason <text>",
	"run":              "tusker start <TASK-ID|W-ID> --background",
	"task start":       "tusker start <TASK-ID>",
	"work start":       "tusker start <TASK-ID> --by <agent>",
	"work heartbeat":   "tusker start <TASK-ID> --by <agent> (rerunning renews your lease)",
	"work retry":       "tusker start <TASK-ID> --by <agent>",
	"work submit":      "tusker done <TASK-ID> --by <agent> --deliverable <text> --verification <text> --gate-verdicts <A1=pass>",
	"work recover":     "tusker done <TASK-ID> --by <actor>",
	"work fail":        "tusker stop <TASK-ID> --failed --by <agent> --reason <text>",
	"work release":     "tusker stop <TASK-ID> --by <agent> --reason <text>",
	"work cancel":      "tusker stop <TASK-ID> --by <agent> --reason <text>",
	"work review":      "tusker review <TASK-ID> --by reviewer:<name>",
	"review submit":    "tusker review <TASK-ID> --verdict pass|changes_requested|blocked ...",
	"wave start":       "tusker start <W-ID>",
	"wave resume":      "tusker start <W-ID>",
	"wave pause":       "tusker stop <W-ID>",
	"batch run":        "tusker start <B-ID>",
	"batch stop":       "tusker stop <B-ID>",
	"relaunch":         "tusker reset",
	"propose":          "tusker done <TASK-ID> --by <actor>",
	"runs redrive":     "tusker runs restart <TASK-ID> --requeue",
	"runs claim":       "tusker start (your own session); the daemon claims background runs itself",
	"runs start":       "tusker start",
	"runs heartbeat":   "tusker start",
	"runs submit":      "tusker done",
	"runs fail":        "tusker stop --failed",
	"runs reclaim":     "tusker runs retire <TASK-ID> --release",
	"update":           "tusker install (same flags; refreshes skills and, with --bin, the PATH link)",
	"dashboard":        "tusker check --fix (rebuilds the generated dashboards)",
	"skill pack":       "tusker show <TASK-ID>",
	"packet":           "tusker show <TASK-ID> (whole ticket); --packet worker|reviewer for automation packets",
	"doctor":           "tusker show <ID> --why",
	"validate":         "tusker check --only validate",
	"reconcile":        "tusker check --fix",
	"reindex":          "tusker check --fix",
	"redrive":          "tusker runs restart <TASK-ID> --requeue",
	"status":           "tusker edit <TASK-ID> --status <state> (tusker list for an overview)",
	"escalate":         "tusker message ask --severity P0|P1|P2 --task <TASK-ID> --body <text>",
	"daemon uninstall": "tusker daemon install --remove",
	"daemon status":    "tusker daemon",
	"next":             "tusker list --next",
	"search":           "tusker list --grep <text>",
	"print":            "tusker show <ID> --styled",
	"open":             "tusker show <ID> --styled",
	"capabilities":     "tusker version --json",
	"purge":            "tusker reset --no-init",
	"refresh":          "tusker daemon run --once",
}

func unknownCommand(command string, args Args) (int, error) {
	replacement, removed := removedCommands[command]
	if !removed {
		replacement, removed = removedCommands[strings.Fields(command + " x")[0]]
	}
	if removed {
		return 1, tuskerError(errorInvalidArg, "tusker "+command+" was removed", withHint("use "+replacement))
	}
	matches := suggestCommands(command)
	hint := "run `tusker help` for the index"
	if len(matches) > 0 {
		hint = "did you mean: tusker " + strings.Join(matches, ", tusker ") + "; " + hint
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": false, "error": errorToIssue(tuskerError(errorInvalidArg, "unknown command: "+command, withHint(hint)))})
		return 1, nil
	}
	fmt.Fprintf(os.Stderr, "Unknown command: tusker %s\n", command)
	for _, m := range matches {
		if c := lookupCommand(m); c != nil {
			fmt.Fprintf(os.Stderr, "  did you mean: tusker %-24s %s\n", m, c.Summary)
		} else {
			fmt.Fprintf(os.Stderr, "  did you mean: tusker %s\n", m)
		}
	}
	if len(matches) == 0 {
		if head := strings.Fields(command)[0]; len(commandChildren(head)) > 0 || isHelpGroup(head) {
			fmt.Fprintf(os.Stderr, "  tusker help %s: its commands\n", head)
		} else {
			fmt.Fprintln(os.Stderr, "  tusker help: the index of commands")
		}
	}
	return 1, nil
}

// verbAliases maps what an agent types to the command that does it.
var verbAliases = map[string][]string{
	"create": {"new"}, "add": {"new"}, "make": {"new"},
	"update": {"edit"}, "change": {"edit"}, "set": {"edit"}, "modify": {"edit"},
	"read": {"show"}, "get": {"show"}, "view": {"show"}, "open": {"show"}, "cat": {"show"}, "describe": {"show"},
	"ls": {"list"}, "find": {"list", "docs find"}, "search": {"list", "docs find"},
	"finish": {"done"}, "complete": {"done"}, "close": {"done"},
	"cancel": {"stop"}, "abort": {"stop"}, "drop": {"stop"},
	"begin": {"start"}, "claim": {"start"},
}

// nounKinds are record kinds that live under new, edit and list.
var nounKinds = map[string][]string{
	"gate": {"new gate", "edit <GATE-ID> --status satisfied"}, "task": {"new task", "edit <TASK-ID>", "list tasks"}, "epic": {"new epic", "list"},
	"decision": {"new decision"}, "wave": {"new wave", "edit <W-ID> --add <TASK-IDs>", "list waves"}, "doc": {"new doc", "docs find"},
	"docs": {"docs find", "docs tree"},
}

// suggestCommands ranks visible commands for a mistyped command. A typed
// word that names a record kind (gate) or a verb (create) maps to the
// command that handles it; otherwise the verb, the last word, must match:
// `docs find` is never answered with `docs verify`.
func suggestCommands(typed string) []string {
	typed = strings.ToLower(strings.TrimSpace(typed))
	words := strings.Fields(typed)
	if len(words) == 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(names ...string) {
		for _, name := range names {
			head := strings.Fields(name)
			known := lookupCommand(name) != nil || len(commandChildren(name)) > 0 || lookupCommand(head[0]) != nil
			if !seen[name] && known {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	if len(words) == 1 {
		add(nounKindsFor(words[0])...)
		add(verbAliases[words[0]]...)
	} else if kinds := nounKinds[words[0]]; len(kinds) > 0 && lookupCommand(words[0]) == nil && len(commandChildren(words[0])) == 0 {
		add(kinds...)
	} else if aliases := verbAliases[words[0]]; len(aliases) > 0 && lookupCommand(words[0]) == nil {
		add(aliases...)
	}
	last := words[len(words)-1]
	type scored struct {
		name  string
		score int
	}
	var hits []scored
	for _, c := range cliCommands {
		if c.Hidden || seen[c.Name] {
			continue
		}
		score := 0
		if d := editDistance(typed, c.Name); d <= 2 {
			score += 10 - d
		}
		parts := strings.Fields(c.Name)
		verb := parts[len(parts)-1]
		switch {
		case len(words) == 1 && verb == last:
			score += 4
		case len(words) == 1 && len(last) >= 3 && (strings.Contains(verb, last) || (len(last) >= 4 && editDistance(verb, last) <= 1)):
			score += 2
		case len(words) > 1 && verb == last:
			score += 4
		case len(words) > 1 && len(last) >= 3 && editDistance(verb, last) <= 1:
			score += 3
		}
		if len(words) > 1 && parts[0] != words[0] && editDistance(typed, c.Name) > 2 {
			continue
		}
		if score > 0 && score < 3 && editDistance(typed, c.Name) > 2 {
			continue
		}
		if score > 0 {
			hits = append(hits, scored{c.Name, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	for i := 0; i < len(hits) && len(out) < 5; i++ {
		add(hits[i].name)
	}
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

func nounKindsFor(word string) []string {
	if kinds := nounKinds[word]; len(kinds) > 0 {
		return kinds
	}
	return nil
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

func printCommandBlock(c *cliCommand, full bool) {
	fmt.Printf("tusker %s — %s\n", c.Name, c.Summary)
	if full {
		fmt.Printf("  group: %s\n", c.Group)
	}
	if c.Use != "" {
		fmt.Printf("  use:   %s\n", c.Use)
	}
	if c.Avoid != "" {
		fmt.Printf("  avoid: %s\n", c.Avoid)
	}
	if c.Usage != "" {
		fmt.Println("  usage:")
		for _, line := range strings.Split(c.Usage, "\n") {
			fmt.Printf("    %s\n", line)
		}
	}
}

// printRefs prints each distinct reference printer once; most families share
// one printer across their subcommands.
func printRefs(cmds []*cliCommand) {
	seen := map[uintptr]bool{}
	for _, c := range cmds {
		if c.Ref == nil {
			continue
		}
		ptr := reflect.ValueOf(c.Ref).Pointer()
		if seen[ptr] {
			continue
		}
		seen[ptr] = true
		fmt.Println("\nReference:")
		c.Ref()
	}
}
