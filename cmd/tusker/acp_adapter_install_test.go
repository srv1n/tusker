package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestACPAdapterDoctorReportsMissingStateWithoutCreatingIt(t *testing.T) {
	stateRoot := filepath.Join(t.TempDir(), "state")
	missingDigest := "sha256:" + strings.Repeat("a", 64)
	before, err := doctorACPAdapter(ACPAdapterDoctorRequest{StateRoot: stateRoot, BundleDigest: missingDigest})
	if err != nil || before.Installed || before.Configured || before.Authenticated {
		t.Fatalf("missing-state doctor = %#v err=%v", before, err)
	}
	if _, err := os.Lstat(filepath.Join(stateRoot, "acp-adapters")); !os.IsNotExist(err) {
		t.Fatalf("doctor created state: %v", err)
	}

}

func TestACPAdapterArgsAndReceiptAreBounded(t *testing.T) {
	if err := validateACPAdapterCommandArgs(Args{"json": "true", "artifact": "/x"}, "json", "bundle-digest"); err == nil {
		t.Fatal("cross-subcommand flag was accepted")
	}
	if err := validateACPAdapterCommandArgs(Args{"json": "true", "_pos0": "extra"}, "json"); err == nil {
		t.Fatal("positional argument was accepted")
	}
	oversized := filepath.Join(t.TempDir(), "receipt")
	if err := os.WriteFile(oversized, []byte(strings.Repeat("x", int(acpAdapterInstallMaxReceiptBytes)+1)), 0o400); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readACPAdapterInstallReceipt(oversized); err == nil || !strings.Contains(err.Error(), "size") {
		t.Fatalf("oversized receipt error = %v", err)
	}
}
