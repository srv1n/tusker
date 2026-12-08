package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A starter that cannot be alive: PIDs never reach this value on darwin or
// default Linux.
const deadTestStarter = "pid:4999999@2000-01-01T00:00:00Z"

type janitorTestProc struct {
	pid  int
	done chan struct{}
}

func (p janitorTestProc) stopped(within time.Duration) bool {
	select {
	case <-p.done:
		return true
	case <-time.After(within):
		return false
	}
}

// startJanitorTestGroup starts a sleeping group leader with a child, reaped by
// a goroutine so a stopped group does not linger as a zombie.
func startJanitorTestGroup(t *testing.T) janitorTestProc {
	t.Helper()
	cmd := exec.Command("sh", "-c", "sleep 30 & wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := janitorTestProc{pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	t.Cleanup(func() { _ = syscall.Kill(-p.pid, syscall.SIGKILL); <-p.done })
	return p
}

// A4: three interrupted attempts of one gate never overlap: each new attempt
// stops the dead starter's copy first. Two gates never share the slot.
func TestJanitorGateSingleCopy(t *testing.T) {
	slowTest(t)
	store := openInventoryTestStore(t)
	dir := t.TempDir()
	const owner = "landing_gate:lane-single"
	for i := range 3 {
		orphan := startJanitorTestGroup(t)
		if _, err := store.recordOwnedProcess(owner, processKindCheck, orphan.pid, orphan.pid, mustStart(t, orphan.pid), deadTestStarter); err != nil {
			t.Fatal(err)
		}
		out, err := runV7OwnedLandingGateCommand(context.Background(), owner, dir, "if kill -0 "+strconv.Itoa(orphan.pid)+" 2>/dev/null; then echo overlap; else echo alone; fi", false)
		if err != nil || strings.TrimSpace(string(out)) != "alone" {
			t.Fatalf("attempt %d: %q %v", i, out, err)
		}
	}
	lock := filepath.Join(dir, "slot")
	var wg sync.WaitGroup
	outs := make([]string, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, _ := runV7OwnedLandingGateCommand(context.Background(), "landing_gate:slot-"+strconv.Itoa(i), dir, "mkdir "+lock+" || echo overlap; sleep 0.3; rmdir "+lock, false)
			outs[i] = string(out)
		}()
	}
	wg.Wait()
	if strings.Contains(strings.Join(outs, ""), "overlap") {
		t.Fatalf("two gates ran at once: %q", outs)
	}
}

func mustStart(t *testing.T, pid int) string {
	t.Helper()
	start, ok := processStartTime(pid)
	if !ok {
		t.Fatalf("no start time for %d", pid)
	}
	return start
}

// A4: watchdog exits while a passed review is landing count toward the
// crash-loop breaker; once open, the landing pauses with a visible reason.
func TestCrashLoopBreakerCountsLandingRestarts(t *testing.T) {
	slowTest(t)
	env := newReviewPassEnv(t, map[string]string{"reviewed.txt": "reviewed\n"}, []string{"reviewed.txt"})
	env.submitProposal(t, "pass")
	t.Setenv(daemonLaunchdEnvKey, "1")
	exits := 0
	previous := daemonWatchdogExit
	daemonWatchdogExit = func(string) { exits++ }
	t.Cleanup(func() { daemonWatchdogExit = previous })
	store := env.daemon.store
	now := time.Now().UTC()
	var status daemonCrashLoopStatus
	for i := 0; i <= daemonCrashLoopBurst; i++ {
		var err error
		if status, err = store.beginManagedDaemonStart(false, now); err != nil {
			t.Fatal(err)
		}
		if err := store.SetSetting("daemon_watchdog_beat_at", now.Add(-time.Hour).Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
		env.daemon.checkWatchdogOrExit(now, time.Second)
	}
	if status, _ = store.beginManagedDaemonStart(false, now); !status.Open || exits != daemonCrashLoopBurst+1 {
		t.Fatalf("breaker not open after %d watchdog exits: %+v", exits, status)
	}
	env.passHandler(t)
	if env.landed() {
		t.Fatal("landing ran with the crash-loop breaker open")
	}
	if run := env.latestRun(t); !strings.Contains(run.LastError, "landing paused: daemon circuit open") || run.ReasonCode != "" {
		t.Fatalf("pause reason not visible: %q (code %q)", run.LastError, run.ReasonCode)
	}
}
