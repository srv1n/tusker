package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestSelfServiceProcessHelper is the disposable helper-process entry point
// for TestSelfServiceProcess. The parent spawns the test binary with
// -test.run=^TestSelfServiceProcessHelper$ and TUSKER_SELF_SERVICE_HELPER=1;
// the helper runs exactly one CLI argv through the actual CLI parser and
// dispatch (parseCLI + run, the same entry main uses) against the disposable
// vault and state root it inherits, then exits with the command's exit code.
// Each spawn starts cold and exits at the planned recovery boundary, so every
// cross-process read proves durable reopen. Only disposable helper processes
// controlled by this harness are ever launched, with fake runners and
// explicit state roots; a resident daemon is never started.
func TestSelfServiceProcessHelper(t *testing.T) {
	if os.Getenv("TUSKER_SELF_SERVICE_HELPER") != "1" {
		t.Skip("not a helper process")
	}
	if root := strings.TrimSpace(os.Getenv("TUSKER_PROC_STATE_ROOT")); root != "" {
		_ = os.Setenv("TUSKER_STATE_ROOT", root)
	}
	// TestMain isolates the helper's global config; re-point it at the
	// parent's global config, the only layer that defines runner profiles.
	if config := strings.TrimSpace(os.Getenv("TUSKER_PROC_CONFIG")); config != "" {
		_ = os.Setenv("TUSKER_CONFIG", config)
	}
	argv := strings.Split(os.Getenv("TUSKER_HELPER_ARGV"), "\n")
	command, args := parseCLI(append([]string{"tusker"}, argv...))
	exitCode, err := run(command, args)
	if err != nil {
		issue := errorToIssue(err)
		if args.Bool("json") {
			emitJSON(map[string]any{"ok": false, "error": issue})
		} else {
			loc := ""
			if issue.Path != "" {
				loc = issue.Path + ": "
			}
			fmt.Fprintf(os.Stderr, "[%s] %s%s\n", issue.Code, loc, issue.Message)
			if issue.Hint != "" {
				fmt.Fprintf(os.Stderr, "  hint: %s\n", issue.Hint)
			}
		}
		if exitCode == 0 {
			exitCode = 1
		}
	}
	os.Exit(exitCode)
}

// procSelfServiceHarness builds the disposable vault, state root, project,
// and wave fixtures for the process-boundary qualification. Everything lives
// under temp dirs; the operator's projects are never touched.
type procSelfServiceHarness struct {
	vault     string
	stateRoot string
	project   RegisteredProject
	store     *RuntimeStore
}

func (h *procSelfServiceHarness) openStore(t *testing.T) {
	t.Helper()
	if h.store != nil {
		t.Fatal("process harness store already open across a helper boundary")
	}
	store, err := OpenRuntimeStore(h.stateRoot)
	if err != nil {
		t.Fatal(err)
	}
	h.store = store
}

func (h *procSelfServiceHarness) closeStore(t *testing.T) {
	t.Helper()
	if h.store == nil {
		return
	}
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	h.store = nil
}

// cli spawns one disposable helper process running a single CLI argv through
// the real parser and dispatch, and returns its combined output and exit
// code. The harness store must be closed across the call so the helper owns
// the only open handle at the recovery boundary.
func (h *procSelfServiceHarness) cli(t *testing.T, argv ...string) (string, int) {
	t.Helper()
	if h.store != nil {
		t.Fatal("process harness store must be closed across a helper boundary")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSelfServiceProcessHelper$")
	cmd.Env = append(scrubAgentSessionEnv(os.Environ()),
		"TUSKER_SELF_SERVICE_HELPER=1",
		"TUSKER_PROC_STATE_ROOT="+h.stateRoot,
		"TUSKER_PROC_CONFIG="+userGlobalTuskerConfigPath(),
		"TUSKER_HELPER_ARGV="+strings.Join(argv, "\n"),
	)
	output, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("helper process failed to run: %v\n%s", err, output)
		}
		code = exitErr.ExitCode()
	}
	return string(output), code
}
