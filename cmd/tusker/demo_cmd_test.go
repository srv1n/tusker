package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// tuskerCLIName is the argv[0] basename that makes this test binary act as
// the real CLI (see TestMain), so process-level tests never rebuild Tusker.
const tuskerCLIName = "tusker"

var tuskerCLI struct {
	once sync.Once
	path string
	err  error
}

// tuskerCLIBinary returns a path that runs the Tusker CLI as a subprocess. It
// is a symlink named "tusker" to the already-built test binary.
func tuskerCLIBinary(t *testing.T) string {
	t.Helper()
	tuskerCLI.once.Do(func() {
		exe, err := os.Executable()
		if err != nil {
			tuskerCLI.err = err
			return
		}
		dir, err := os.MkdirTemp(testSuiteTempRoot, "cli-")
		if err != nil {
			tuskerCLI.err = err
			return
		}
		tuskerCLI.path = filepath.Join(dir, tuskerCLIName)
		tuskerCLI.err = os.Symlink(exe, tuskerCLI.path)
	})
	if tuskerCLI.err != nil {
		t.Fatalf("prepare tusker CLI: %v", tuskerCLI.err)
	}
	return tuskerCLI.path
}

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
