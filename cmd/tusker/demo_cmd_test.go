package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

var demoTestBinOnce sync.Once
var demoTestBin string
var demoTestBinErr error

func demoTestBinary(t *testing.T) string {
	t.Helper()
	demoTestBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "tusker-demo-test-bin")
		if err != nil {
			demoTestBinErr = err
			return
		}
		demoTestBin = filepath.Join(dir, "tusker")
		cmd := exec.Command("go", "build", "-o", demoTestBin, "./cmd/tusker")
		cmd.Dir = repoRootForTest()
		if out, err := cmd.CombinedOutput(); err != nil {
			demoTestBinErr = errFile("go build ./cmd/tusker: " + err.Error() + ": " + string(out))
		}
	})
	if demoTestBinErr != nil {
		t.Skipf("skipping demo e2e: %s", demoTestBinErr.Error())
	}
	return demoTestBin
}

func errFile(message string) error {
	return &demoBuildError{message: message}
}

type demoBuildError struct{ message string }

func (e *demoBuildError) Error() string { return e.message }

func repoRootForTest() string {
	if root := os.Getenv("TUSKER_TEST_REPO_ROOT"); root != "" {
		return root
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	// cmd/tusker -> repo root.
	if filepath.Base(wd) == "tusker" {
		return filepath.Dir(filepath.Dir(wd))
	}
	return wd
}
