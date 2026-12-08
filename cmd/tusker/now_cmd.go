package main

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

// nowCmd is `tusker now [<EPIC|WAVE>] [--all] [--json] [--project <id>]`: the
// glanceable "where are we" view. With no ID it lists the active epics and
// waves; with an ID it prints that unit's tasks in dependency order.
func nowCmd(args Args) error {
	// A bare flag swallows the next word, so `now --json DPR` gives DPR back here.
	id := strings.TrimSpace(args.String("_pos0"))
	for _, flag := range []string{"json", "all", "dormant"} {
		if v := args.String(flag); v != "" && v != "true" && v != "false" {
			args[flag] = "true"
			id = firstNonEmpty(id, strings.TrimSpace(v))
		}
	}
	now := time.Now().UTC()
	in, project, err := cliNowInput(args, now)
	if err != nil {
		return err
	}
	if id != "" {
		detail, ok := buildNowUnit(in, id)
		if !ok {
			return tuskerError(errorNotFound, "no epic or wave named "+id, withHint("list them with `tusker now --all`"))
		}
		if args.Bool("json") {
			emitJSON(detail)
			return nil
		}
		fmt.Print(renderNowUnitTextMode(detail, now, args.Bool("all"), args.Bool("dormant")))
		return nil
	}
	view := buildNowView(in, project)
	if args.Bool("json") {
		emitJSON(view)
		return nil
	}
	fmt.Print(renderNowTextMode(view, now, args.Bool("all"), args.Bool("dormant")))
	return nil
}

// cliNowInput reads the same snapshot the web UI serves, falling back to the
// vault's notes alone when the repo has no runtime registration yet.
func cliNowInput(args Args, now time.Time) (nowInput, string, error) {
	snap, err := cliServeSnapshot(args)
	if err == nil {
		return nowInputFromSnapshot(snap, now), snap.projectName, nil
	}
	// With no --project the vault alone answers the question; runs only add live
	// daemon leases, so a missing database or an unregistered repo is not fatal.
	if args.String("project") != "" {
		return nowInput{}, "", err
	}
	vault, vaultErr := resolveVaultPath(args, false)
	if vaultErr != nil {
		return nowInput{}, "", vaultErr
	}
	notes, notesErr := listAllNotes(vault)
	if notesErr != nil {
		return nowInput{}, "", notesErr
	}
	in := nowInputFromNotes(notes, now)
	if in.Vault == "" {
		in = in.withVault(vault)
	}
	return in, filepath.Base(v7RepoRoot(vault)), nil
}

func (s *serveServer) handleNow(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	serveJSON(w, http.StatusOK, buildNowView(nowInputFromSnapshot(snap, s.now()), snap.projectName))
}

func (s *serveServer) handleNowUnit(w http.ResponseWriter, r *http.Request, id string) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	detail, ok := buildNowUnit(nowInputFromSnapshot(snap, s.now()), strings.TrimSpace(id))
	if !ok {
		serveJSON(w, http.StatusNotFound, map[string]any{"error": "no epic or wave named " + id})
		return
	}
	serveJSON(w, http.StatusOK, detail)
}
