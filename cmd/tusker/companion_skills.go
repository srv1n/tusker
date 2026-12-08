package main

import (
	"fmt"
	"os"
	"path/filepath"

	docsconsolidate "tusker/skills/tusker-docs-consolidate"
)

// companionSkill ships embedded in the binary and installs next to the
// tusker skill wherever that one goes.
type companionSkill struct {
	name  string
	files func() ([]docsconsolidate.File, error)
}

var companionSkills = []companionSkill{
	{name: docsconsolidate.Name, files: docsconsolidate.Files},
}

// companionInstall reports one companion destination and what happened.
type companionInstall struct {
	Path   string `json:"path"`
	Mode   string `json:"mode"`
	LinkTo string `json:"kept_link_to,omitempty"`
}

// installCompanionSkills installs every companion skill beside the tusker
// skill at tuskerDestination, in the same mode. A destination that already is
// a live symlink to a skill folder (a developer linking a checkout) is kept.
//
// In a repo that commits its skills as copies, a companion the repo does not
// already track is left out: installing it would add untracked files the
// repo never chose.
func installCompanionSkills(tuskerDestination, mode, sourceArg, repoRoot string) ([]companionInstall, error) {
	var installed []companionInstall
	trackedCopies := repoRoot != "" && isRepoLocalSkillDestination(tuskerDestination, repoRoot) && repoTracksSkillCopy(repoRoot, tuskerDestination)
	for _, skill := range companionSkills {
		destination := filepath.Join(filepath.Dir(tuskerDestination), skill.name)
		if trackedCopies && !repoTracksSkillCopy(repoRoot, destination) {
			installed = append(installed, companionInstall{Path: destination, Mode: "skipped"})
			continue
		}
		if target, ok := liveSkillLink(destination); ok {
			installed = append(installed, companionInstall{Path: destination, Mode: "kept", LinkTo: target})
			continue
		}
		var err error
		if mode == skillInstallModeLink {
			err = linkCompanionSkill(skill.name, destination, tuskerDestination, sourceArg)
		} else {
			err = copyCompanionSkill(skill, destination)
		}
		if err != nil {
			return installed, fmt.Errorf("install %s skill at %s: %w", skill.name, destination, err)
		}
		installed = append(installed, companionInstall{Path: destination, Mode: mode})
	}
	return installed, nil
}

func copyCompanionSkill(skill companionSkill, destination string) error {
	files, err := skill.files()
	if err != nil {
		return err
	}
	return replaceSkillInstallDestination(destination, func(stage string) error {
		for _, file := range files {
			if err := writeText(filepath.Join(stage, filepath.FromSlash(file.Relative)), file.Content); err != nil {
				return err
			}
		}
		return nil
	})
}

// linkCompanionSkill links the companion to its folder beside the canonical
// tusker skill source, relative exactly when the tusker link is relative.
func linkCompanionSkill(name, destination, tuskerDestination, sourceArg string) error {
	source, err := canonicalSkillSourceDir(sourceArg)
	if err != nil {
		return err
	}
	if !fileExists(filepath.Join(filepath.Dir(source), name, "SKILL.md")) {
		return fmt.Errorf("companion skill source is missing: %s", filepath.Join(filepath.Dir(source), name))
	}
	target := filepath.Join(filepath.Dir(skillSymlinkTarget(source, tuskerDestination)), name)
	return replaceSkillInstallDestination(destination, func(stage string) error {
		return os.Symlink(target, stage)
	})
}

// liveSkillLink reports whether path is a symlink that resolves to a folder
// holding a SKILL.md, and where it points.
func liveSkillLink(path string) (string, bool) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return "", false
	}
	target, err := os.Readlink(path)
	if err != nil || !fileExists(filepath.Join(path, "SKILL.md")) {
		return "", false
	}
	return target, true
}
