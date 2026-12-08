package main

import (
	"fmt"
	"path/filepath"
)

// cliServeSnapshot builds the same read model `tusker serve` renders, for the
// project named by --project or the current vault.
func cliServeSnapshot(args Args) (serveSnapshot, error) {
	if args.String("project") != "" && args.String("vault") != "" {
		return serveSnapshot{}, tuskerError(errorInvalidArg, "use either --project or --vault")
	}
	store, err := OpenRuntimeStoreReadOnly(DefaultStateRoot())
	if err != nil {
		return serveSnapshot{}, err
	}
	defer store.Close()
	server := newServeServer("", "", "", store, nil)
	if args.String("project") == "" {
		vault, err := resolveVaultPath(args, false)
		if err != nil {
			return serveSnapshot{}, err
		}
		server.vaultPath, server.repoRoot = vault, filepath.Dir(vault)
	}
	project, err := server.projectForSnapshot(args.String("project"))
	if err != nil {
		return serveSnapshot{}, err
	}
	return server.buildSnapshotForProject(project, false)
}

func waveListCmd(args Args) error {
	snap, err := cliServeSnapshot(args)
	if err != nil {
		return err
	}
	waves := serveWaveList(snap)
	if args.Bool("json") {
		emitJSON(waves)
		return nil
	}
	hidden := 0
	for _, wave := range waves {
		if wave.Dormant != args.Bool("dormant") && !args.Bool("all") {
			if wave.Dormant {
				hidden++
			}
			continue
		}
		// done counts only finished work; cancelled members are shown beside it
		// so a withdrawn wave does not read as "nothing happened".
		touched := ""
		if wave.LastTouched != "" {
			touched = "  last_touched=" + shortDate(wave.LastTouched)
		}
		fmt.Printf("%s  %s  status=%s  authorization=%s  tasks=%d done=%d review=%d cancelled=%d%s\n", wave.ID, wave.Title, wave.Status, wave.Authorization, wave.MemberCount, wave.DoneCount, wave.ReviewCount, wave.CancelledCount, touched)
	}
	if hidden > 0 {
		fmt.Printf("%d dormant waves (no member touched in %d+ days): --dormant lists them\n", hidden, loadLifecycleConfig(snap.project.VaultRoot).DormantDays)
	}
	return nil
}
