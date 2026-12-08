package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

var fakeACPBuild struct {
	sync.Once
	path string
	err  error
}

// fakeACPBinary builds the provider-free fake ACP agent in testdata once per
// suite run; ACP runner tests drive it in place of a real provider.
func fakeACPBinary(t *testing.T) string {
	t.Helper()
	fakeACPBuild.Do(func() {
		root := repoRootForFreshCloneTest(t)
		tmp, err := os.MkdirTemp("", "tusker-fake-acp-")
		if err != nil {
			fakeACPBuild.err = err
			return
		}
		fakeACPBuild.path = filepath.Join(tmp, "fake-acp")
		cmd := exec.Command("go", "build", "-trimpath", "-o", fakeACPBuild.path, "./cmd/tusker/testdata/fake_acp")
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeACPBuild.err = fmt.Errorf("build fake ACP: %w\n%s", err, out)
		}
	})
	if fakeACPBuild.err != nil {
		t.Fatal(fakeACPBuild.err)
	}
	return fakeACPBuild.path
}
