package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSymlinkProvenanceReadsLiveTarget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	first := filepath.Join(root, "first", "tusker")
	second := filepath.Join(root, "second", "tusker")
	if err := installSkillPayloadCopy(first); err != nil {
		t.Fatal(err)
	}
	if err := installSkillPayloadCopy(second); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link", "tusker")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(first, link); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillMaterialization(link); got.Status != "current" || got.SourceKind != skillInstallModeLink {
		t.Fatalf("live first symlink = %#v", got)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(second, link); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillMaterialization(link); got.Status != "current" {
		t.Fatalf("retargeted symlink used stale cache: %#v", got)
	}
	assetPath := filepath.Join(second, "assets", "authoring-contract.yaml")
	asset, err := os.ReadFile(assetPath)
	if err != nil {
		t.Fatal(err)
	}
	currentContract, err := embeddedAuthoringContractProvenance()
	if err != nil {
		t.Fatal(err)
	}
	staleAsset := strings.Replace(string(asset), "contract_version: "+currentContract.Version, "contract_version: 1.0.0", 1)
	staleContract, err := authoringContractProvenanceFromRaw([]byte(staleAsset))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeText(assetPath, staleAsset); err != nil {
		t.Fatal(err)
	}
	compatibilityPath := filepath.Join(second, "assets", skillCompatibilityFilename)
	compatibility, err := os.ReadFile(compatibilityPath)
	if err != nil {
		t.Fatal(err)
	}
	staleCompatibility := strings.Replace(string(compatibility), "version: "+currentContract.Version, "version: "+staleContract.Version, 1)
	staleCompatibility = strings.Replace(staleCompatibility, "fingerprint: "+currentContract.Fingerprint, "fingerprint: "+staleContract.Fingerprint, 1)
	if err := writeText(compatibilityPath, staleCompatibility); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillMaterialization(link); got.Status != "stale" {
		t.Fatalf("compatible symlink with older factory contract = %#v", got)
	}
}

func TestSkillBundleProvenanceIsPortable(t *testing.T) {
	t.Parallel()
	repo, tempRoot := t.TempDir(), t.TempDir()
	out := filepath.Join(tempRoot, "bundle")
	if err := skillBundleCmd(Args{"repo": repo, "out": out, "quiet": "true"}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{filepath.Join(".agents", "skills", "tusker", skillProvenanceFilename), filepath.Join(".claude", "skills", "tusker", skillProvenanceFilename)} {
		raw, err := os.ReadFile(filepath.Join(out, rel))
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{repo, out, tempRoot} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("bundle provenance leaked local path %q: %s", forbidden, raw)
			}
		}
	}
}

func TestSymlinkMatchingMetadataWithoutCanonicalPackageIsIncompatible(t *testing.T) {
	repo := t.TempDir()
	fake := filepath.Join(t.TempDir(), "tusker")
	raw, err := os.ReadFile(filepath.Join("..", "..", "skills", "tusker", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(fake, "SKILL.md"), string(raw)); err != nil {
		t.Fatal(err)
	}
	for _, destination := range []string{filepath.Join(repo, ".agents", "skills", "tusker"), filepath.Join(repo, ".claude", "skills", "tusker")} {
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(fake, destination); err != nil {
			t.Fatal(err)
		}
		if got := inspectSkillMaterialization(destination); got.Status != "incompatible" {
			t.Fatalf("fake matching-metadata symlink = %#v", got)
		}
	}
}

func TestSkillBundleRefusesBroadOrArbitraryExistingOutput(t *testing.T) {
	repo := t.TempDir()
	sentinel := filepath.Join(repo, "sentinel.txt")
	if err := writeText(sentinel, "keep\n"); err != nil {
		t.Fatal(err)
	}
	if err := skillBundleCmd(Args{"repo": repo, "out": repo, "quiet": "true"}); err == nil {
		t.Fatal("bundle accepted repository root as output")
	}
	arbitrary := filepath.Join(t.TempDir(), "existing")
	if err := writeText(filepath.Join(arbitrary, "sentinel.txt"), "keep\n"); err != nil {
		t.Fatal(err)
	}
	if err := skillBundleCmd(Args{"repo": repo, "out": arbitrary, "quiet": "true"}); err == nil || !strings.Contains(err.Error(), "arbitrary existing") {
		t.Fatalf("bundle accepted arbitrary existing directory: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(arbitrary, "sentinel.txt")); err != nil || string(got) != "keep\n" {
		t.Fatalf("bundle touched arbitrary sentinel: %q (%v)", got, err)
	}
	external := t.TempDir()
	link := filepath.Join(t.TempDir(), "bundle-link")
	if err := os.Symlink(external, link); err != nil {
		t.Fatal(err)
	}
	if err := skillBundleCmd(Args{"repo": repo, "out": link, "quiet": "true"}); err == nil || !strings.Contains(err.Error(), "not a symlink") {
		t.Fatalf("bundle accepted symlink output: %v", err)
	}
}

func authoringContractSchemaVersionForTest(t *testing.T) string {
	t.Helper()
	contract, err := embeddedAuthoringContractProvenance()
	if err != nil {
		t.Fatal(err)
	}
	return contract.Version
}

func TestMaterializedSkillProvenanceClassifiesFreshnessAndLocalEdits(t *testing.T) {
	t.Parallel()
	destination := filepath.Join(t.TempDir(), "tusker")
	if err := installSkillPayloadCopy(destination); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillMaterialization(destination); got.Status != "current" || got.Manifest == nil {
		t.Fatalf("current copy provenance = %#v", got)
	}
	if err := os.Remove(filepath.Join(destination, skillProvenanceFilename)); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillMaterialization(destination); got.Status != "missing_provenance" {
		t.Fatalf("missing manifest status = %#v", got)
	}
	contract, err := embeddedAuthoringContractProvenance()
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSkillMaterializationProvenanceWithContract(destination, "embedded", portableSkillSourceIdentity("embedded"), contract); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(destination, skillProvenanceFilename)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeText(manifestPath, strings.Replace(string(raw), "authoring_contract_version: "+authoringContractSchemaVersionForTest(t), "authoring_contract_version: 0.0.0", 1)); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillMaterialization(destination); got.Status != "incompatible" {
		t.Fatalf("manifest/package contradiction status = %#v", got)
	}
	if err := writeText(manifestPath, strings.Replace(string(raw), "schema: tusker.skill-materialization/v1", "schema: tusker.skill-materialization/v0", 1)); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillMaterialization(destination); got.Status != "incompatible" {
		t.Fatalf("incompatible copy status = %#v", got)
	}
	if err := writeText(manifestPath, string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := writeText(filepath.Join(destination, "SKILL.md"), "local edit\n"); err != nil {
		t.Fatal(err)
	}
	if got := inspectSkillMaterialization(destination); got.Status != "locally_modified" {
		t.Fatalf("edited copy status = %#v", got)
	}
}
