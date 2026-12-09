package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"tusker/internal/docgraph"
)

func reindex(args Args) error {
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	v7Vault := isV7VaultLayout(vaultPath)
	notes, err := listAllNotes(vaultPath)
	if err != nil {
		return err
	}
	fixedLinks := 0
	if args.Bool("fix-links") {
		fixedLinks, err = repairRecordIDMirrors(notes)
		if err != nil {
			return err
		}
		if fixedLinks > 0 {
			notes, err = listAllNotes(vaultPath)
			if err != nil {
				return err
			}
		}
	}
	var epics, tasks, docs, links []map[string]any
	var records []map[string]any
	epicMap := map[string]Note{}
	for _, note := range notes {
		if stringField(note.Data, "type") == "epic" {
			epicMap[stringField(note.Data, "id")] = note
		}
	}
	for _, note := range notes {
		base := baseIndexShape(note)
		records = append(records, base)
		noteType := stringField(note.Data, "type")
		switch noteType {
		case "epic":
			base["owner"] = stringField(note.Data, "owner")
			base["summary"] = stringField(note.Data, "summary")
			base["spec_source"] = stringField(note.Data, "spec_source")
			base["target_release"] = stringField(note.Data, "target_release")
			base["docs"] = normalizeList(note.Data["docs"])
			epics = append(epics, base)
		case "task":
			epicRef := wikiTarget(note.Data["epic"])
			if epicRef == "" {
				epicRef = stringField(note.Data, "epic")
			}
			base["change_type"] = stringField(note.Data, "change_type")
			base["kind"] = firstNonEmpty(stringField(note.Data, "kind"), stringField(note.Data, "change_type"))
			base["size"] = stringField(note.Data, "size")
			base["risk"] = stringField(note.Data, "risk")
			base["priority"] = stringField(note.Data, "priority")
			base["domains"] = normalizeList(note.Data["domains"])
			base["doc_nodes"] = normalizeList(note.Data["doc_nodes"])
			base["delegation"] = stringField(note.Data, "delegation")
			base["surfaces"] = normalizeList(note.Data["surfaces"])
			base["assignee"] = stringField(note.Data, "assignee")
			base["requester"] = stringField(note.Data, "requester")
			base["ai_assistance"] = stringField(note.Data, "ai_assistance")
			base["ai_tools"] = normalizeList(note.Data["ai_tools"])
			base["docs_resolution"] = anySlice(note.Data["docs_resolution"])
			base["verified_at"] = stringField(note.Data, "verified_at")
			base["closed_at"] = stringField(note.Data, "closed_at")
			base["work_revision"] = intField(note.Data, "work_revision")
			base["dod_code_complete"] = boolField(note.Data, "dod_code_complete")
			base["dod_user_verified"] = boolField(note.Data, "dod_user_verified")
			base["due"] = stringField(note.Data, "due")
			base["epic"] = epicRef
			base["epic_record_id"] = stringField(note.Data, "epic_record_id")
			base["epicTitle"] = stringField(epicMap[epicRef].Data, "title")
			tasks = append(tasks, base)
			links = append(links, collectLinks(note)...)
		case "doc":
			nodeID := stringField(note.Data, "node")
			epicRef := wikiTarget(note.Data["epic"])
			base["epic"] = epicRef
			base["epic_record_id"] = stringField(note.Data, "epic_record_id")
			base["epicTitle"] = stringField(epicMap[epicRef].Data, "title")
			base["audience"] = stringField(note.Data, "audience")
			base["node"] = nodeID
			base["kind"] = stringField(note.Data, "kind")
			base["domains"] = normalizeList(note.Data["domains"])
			base["mode"] = stringField(note.Data, "mode")
			base["agent_layer"] = stringField(note.Data, "agent_layer")
			base["source_of_truth"] = normalizeList(note.Data["source_of_truth"])
			base["stale_when_paths"] = normalizeList(note.Data["stale_when_paths"])
			base["doc_intent"] = stringField(note.Data, "doc_intent")
			base["owner_epic"] = wikiTarget(note.Data["owner_epic"])
			base["canon_for"] = wikiTarget(note.Data["canon_for"])
			base["canonical"] = boolField(note.Data, "canonical")
			base["canonical_status"] = stringField(note.Data, "canonical_status")
			base["verified_at"] = firstNonEmpty(stringField(note.Data, "last_verified_at"), stringField(note.Data, "verified_at"))
			base["deprecated"] = boolField(note.Data, "deprecated")
			base["superseded_by"] = stringField(note.Data, "superseded_by")
			base["redirect_from"] = normalizeList(note.Data["redirect_from"])
			base["publish"] = boolField(note.Data, "publish")
			base["publish_lane"] = stringField(note.Data, "publish_lane")
			base["publish_path"] = stringField(note.Data, "publish_path")
			base["publish_description"] = stringField(note.Data, "publish_description")
			base["publish_order"] = optionalIntValue(note.Data["publish_order"])
			base["publish_section_title"] = stringField(note.Data, "publish_section_title")
			base["publish_url"] = stringField(note.Data, "publish_url")
			base["published_at"] = stringField(note.Data, "published_at")
			docs = append(docs, base)
			links = append(links, collectLinks(note)...)
		}
	}
	for _, collection := range [][]map[string]any{epics, tasks, docs} {
		sortByUpdatedDesc(collection)
	}
	counts := map[string]map[string]int{}
	for _, epic := range epics {
		counts[stringValue(epic["id"])] = map[string]int{"tasks": 0, "bug_tasks": 0, "docs": 0, "open": 0, "done": 0}
	}
	for _, task := range tasks {
		c := counts[stringValue(task["epic"])]
		if c == nil {
			continue
		}
		c["tasks"]++
		if stringValue(task["kind"]) == "bug" {
			c["bug_tasks"]++
		}
		status := stringValue(task["status"])
		if status == "done" {
			c["done"]++
		} else if status != "cancelled" {
			c["open"]++
		}
	}
	for _, doc := range docs {
		c := counts[stringValue(doc["epic"])]
		if c == nil {
			continue
		}
		c["docs"]++
	}
	for _, epic := range epics {
		epic["counts"] = counts[stringValue(epic["id"])]
	}
	openTasksByEpic := map[string][]map[string]any{}
	for _, task := range tasks {
		epic := stringValue(task["epic"])
		if epic == "" || !isOpenWorkStatus(stringValue(task["status"])) {
			continue
		}
		openTasksByEpic[epic] = append(openTasksByEpic[epic], task)
	}
	for _, epicNote := range epicMap {
		acronym := stringField(epicNote.Data, "id")
		openTasks := openTasksByEpic[acronym]
		sortTaskMapsForProgressiveList(openTasks)
		list := fmt.Sprintf("_No open tasks. Use `tusker list --epic %s --type task --status done` for closed history._", acronym)
		if len(openTasks) > 0 {
			lines := []string{
				fmt.Sprintf("_Open tasks only. Closed/cancelled work is intentionally omitted; use `tusker list --epic %s --type task --status done` for closed history._", acronym),
				"",
			}
			for _, task := range openTasks {
				meta := compactTaskMeta(task)
				lines = append(lines, fmt.Sprintf("- [[%s]] — %s%s", stringValue(task["id"]), stringValue(task["title"]), meta))
			}
			list = strings.Join(lines, "\n")
		}
		data, body, err := parseFrontmatterMustRead(epicNote.AbsolutePath)
		if err != nil {
			return err
		}
		newBody := replaceSection(body, "## Task stack", list)
		if newBody == body {
			newBody = replaceSection(body, "## Stories", list)
		}
		if newBody != body {
			content, err := serializeDocument(data, newBody, frontmatterOrder["epic"])
			if err != nil {
				return err
			}
			if err := writeText(epicNote.AbsolutePath, content); err != nil {
				return err
			}
		}
	}
	verificationQueue := []map[string]any{}
	for _, item := range tasks {
		if stringValue(item["status"]) != "review" || stringValue(item["verified_at"]) != "" {
			continue
		}
		verificationQueue = append(verificationQueue, map[string]any{
			"id":       item["id"],
			"title":    item["title"],
			"type":     item["type"],
			"kind":     item["kind"],
			"epic":     item["epic"],
			"risk":     item["risk"],
			"priority": item["priority"],
			"path":     item["path"],
		})
	}
	publicationQueue := []map[string]any{}
	publicationManifestDocs := []map[string]any{}
	for _, doc := range docs {
		if !boolValue(doc["publish"]) {
			continue
		}
		entry := map[string]any{"kind": "doc"}
		for key, value := range doc {
			entry[key] = value
		}
		publicationQueue = append(publicationQueue, entry)
		if publicationManifestReady(doc) {
			publicationManifestDocs = append(publicationManifestDocs, publicationManifestItem(doc))
		}
	}
	sortByUpdatedDesc(publicationQueue)
	sortByUpdatedDesc(publicationManifestDocs)
	work := append([]map[string]any{}, tasks...)
	var readyQueue, blockedQueue, verificationReviewQueue, reviewQueue, reworkQueue []map[string]any
	for _, item := range work {
		switch stringValue(item["status"]) {
		case "ready":
			readyQueue = append(readyQueue, item)
		case "blocked":
			blockedQueue = append(blockedQueue, item)
		case "review":
			if stringValue(item["verified_at"]) == "" {
				verificationReviewQueue = append(verificationReviewQueue, item)
			} else {
				reviewQueue = append(reviewQueue, item)
			}
		case "rework":
			reworkQueue = append(reworkQueue, item)
		}
	}
	var configData *Config
	config, _, _, loadErr := loadConfig(vaultPath)
	if loadErr == nil {
		configData = &config
	}
	generatedAt := time.Now().UTC().Format(time.RFC3339)
	summary := map[string]any{
		"generatedAt": generatedAt,
		"counts": map[string]any{
			"epics":             len(epics),
			"tasks":             len(tasks),
			"bugTasks":          countKind(work, "bug"),
			"docs":              len(docs),
			"openWork":          len(readyQueue) + len(blockedQueue) + len(verificationReviewQueue) + len(reviewQueue) + len(reworkQueue),
			"inReview":          countStatus(work, "review"),
			"verificationQueue": len(verificationQueue),
			"publicationQueue":  countNotPublished(publicationQueue),
			"ready":             len(readyQueue),
			"blocked":           len(blockedQueue),
			"verification":      len(verificationReviewQueue),
			"rework":            len(reworkQueue),
		},
	}
	dashboard := map[string]any{
		"generatedAt": generatedAt,
		"counts":      summary["counts"],
		"queues": map[string]any{
			"ready":               readyQueue,
			"blocked":             blockedQueue,
			"verification":        verificationReviewQueue,
			"review":              reviewQueue,
			"rework":              reworkQueue,
			"verification_review": verificationQueue,
			"publication":         publicationQueue,
		},
		"agents": buildAgentsSection(configData, map[string]int{}),
	}
	runtimeSection := loadDashboardRuntime(vaultPath)
	dashboard["runtime"] = runtimeSection
	if counts, ok := dashboard["counts"].(map[string]any); ok {
		counts["running"] = len(anySlice(runtimeSection["active_runs"]))
	}
	if configData != nil {
		dashboard["config"] = map[string]any{
			"poll_interval_seconds": configData.Poll.IntervalSeconds,
			"hook_timeout_seconds":  configData.HookTimeoutSeconds,
			"retry":                 configData.Retry,
			"workspace_root":        configData.Workspace.Root,
		}
	} else {
		dashboard["config"] = nil
	}
	publicationManifest := map[string]any{
		"generatedAt": generatedAt,
		"counts": map[string]any{
			"vault_docs": len(publicationManifestDocs),
		},
		"items": publicationManifestDocs,
		"sources": map[string]any{
			"vault_docs": publicationManifestDocs,
		},
	}
	generatedDir := filepath.Join(vaultPath, "_generated", "indexes")
	if err := ensureDir(generatedDir); err != nil {
		return err
	}
	for _, target := range []struct {
		Name string
		Data any
	}{
		{"epics.index.json", map[string]any{"generatedAt": generatedAt, "items": epics}},
		{"tasks.index.json", map[string]any{"generatedAt": generatedAt, "items": tasks}},
		{"docs.index.json", map[string]any{"generatedAt": generatedAt, "items": docs}},
		{"records.index.json", map[string]any{"generatedAt": generatedAt, "items": records}},
		{"links.index.json", map[string]any{"generatedAt": generatedAt, "items": links}},
		{"verification.index.json", map[string]any{"generatedAt": generatedAt, "items": verificationQueue}},
		{"publication.index.json", publicationManifest},
		{"summary.json", summary},
		{"dashboard.json", dashboard},
	} {
		if err := writeJSON(filepath.Join(generatedDir, target.Name), target.Data); err != nil {
			return err
		}
	}
	for _, stale := range []string{"stories.index.json", "bugs.index.json", "attestation.index.json"} {
		_ = os.Remove(filepath.Join(generatedDir, stale))
	}
	if err := writeVaultReadme(vaultPath, epics, tasks, docs, generatedAt); err != nil {
		return err
	}
	if v7Vault {
		idx, err := loadV7Index(vaultPath)
		if err != nil {
			return err
		}
		if err := buildV7Dashboards(vaultPath, idx); err != nil {
			return err
		}
		leases, err := loadV7Leases(vaultPath)
		if err != nil {
			return err
		}
		summary = v7SummaryIndexData(idx, v7DashboardIndexData(idx, leases))
	}
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "summary": summary, "fixed_links": fixedLinks})
		return nil
	}
	if !args.Bool("quiet") {
		if args.Bool("fix-links") {
			fmt.Printf("Repaired record-id mirrors in %d note%s.\n", fixedLinks, plural(fixedLinks))
		}
		fmt.Printf("Indexed %d epics, %d tasks, %d docs.\n", len(epics), len(tasks), len(docs))
		fmt.Printf("Tracker queues - ready: %d, blocked: %d, verification: %d, review: %d, rework: %d\n", len(readyQueue), len(blockedQueue), len(verificationReviewQueue), len(reviewQueue), len(reworkQueue))
	}
	return nil
}

func repairRecordIDMirrors(notes []Note) (int, error) {
	idToRecordID := map[string]string{}
	for _, note := range notes {
		id := stringField(note.Data, "id")
		recordID := stringField(note.Data, "record_id")
		if id != "" && recordID != "" {
			idToRecordID[id] = recordID
		}
	}

	changed := 0
	for _, note := range notes {
		noteType := stringField(note.Data, "type")
		if !managedNoteType(noteType) {
			continue
		}
		data, body, err := parseFrontmatterMustRead(note.AbsolutePath)
		if err != nil {
			return changed, err
		}
		didChange := false

		setScalarMirror := func(linkField, mirrorField string) {
			target := wikiTarget(data[linkField])
			if target == "" {
				if _, ok := data[mirrorField]; ok && stringField(data, mirrorField) != "" {
					data[mirrorField] = ""
					didChange = true
				}
				return
			}
			recordID := idToRecordID[target]
			if recordID != "" && stringField(data, mirrorField) != recordID {
				data[mirrorField] = recordID
				didChange = true
			}
		}
		setListMirror := func(linkField, mirrorField string) {
			recordIDs := resolveRecordIDsFromMap(idToRecordID, data[linkField])
			if !stringSlicesEqual(normalizeList(data[mirrorField]), recordIDs) {
				data[mirrorField] = recordIDs
				didChange = true
			}
		}

		switch noteType {
		case "epic":
			setListMirror("docs", "docs_record_ids")
		case "task":
			setScalarMirror("epic", "epic_record_id")
			setListMirror("related", "related_record_ids")
			setListMirror("blocks", "blocks_record_ids")
			setListMirror("blocked_by", "blocked_by_record_ids")
		case "doc":
			setScalarMirror("epic", "epic_record_id")
		}

		if !didChange {
			continue
		}
		content, err := serializeDocument(data, body, frontmatterOrderForType(noteType))
		if err != nil {
			return changed, err
		}
		if err := writeText(note.AbsolutePath, content); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

func resolveRecordIDsFromMap(idToRecordID map[string]string, value any) []string {
	var out []string
	for _, link := range normalizeList(value) {
		target := wikiTarget(link)
		out = append(out, idToRecordID[target])
	}
	return out
}

func stringSlicesEqual(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func publicationManifestReady(doc map[string]any) bool {
	if !boolValue(doc["publish"]) {
		return false
	}
	if strings.TrimSpace(stringValue(doc["publish_path"])) == "" {
		return false
	}
	if strings.TrimSpace(stringValue(doc["publish_description"])) == "" {
		return false
	}
	return true
}

func publicationManifestItem(doc map[string]any) map[string]any {
	return map[string]any{
		"source_kind":           "vault_doc",
		"id":                    firstNonEmpty(stringValue(doc["node"]), stringValue(doc["id"])),
		"title":                 stringValue(doc["title"]),
		"path":                  stringValue(doc["path"]),
		"node":                  stringValue(doc["node"]),
		"epic":                  stringValue(doc["epic"]),
		"audience":              stringValue(doc["audience"]),
		"mode":                  stringValue(doc["mode"]),
		"agent_layer":           stringValue(doc["agent_layer"]),
		"source_of_truth":       normalizeList(doc["source_of_truth"]),
		"stale_when_paths":      normalizeList(doc["stale_when_paths"]),
		"doc_intent":            stringValue(doc["doc_intent"]),
		"owner_epic":            stringValue(doc["owner_epic"]),
		"canon_for":             stringValue(doc["canon_for"]),
		"canonical":             boolValue(doc["canonical"]),
		"canonical_status":      stringValue(doc["canonical_status"]),
		"verified_at":           firstNonEmpty(stringValue(doc["last_verified_at"]), stringValue(doc["verified_at"])),
		"deprecated":            boolValue(doc["deprecated"]),
		"superseded_by":         stringValue(doc["superseded_by"]),
		"redirect_from":         normalizeList(doc["redirect_from"]),
		"status":                firstNonEmpty(stringValue(doc["status"]), stringValue(doc["canonical_status"])),
		"publish":               boolValue(doc["publish"]),
		"publish_lane":          stringValue(doc["publish_lane"]),
		"publish_path":          stringValue(doc["publish_path"]),
		"publish_description":   stringValue(doc["publish_description"]),
		"publish_order":         optionalIntValue(doc["publish_order"]),
		"publish_section_title": stringValue(doc["publish_section_title"]),
		"tags":                  normalizeList(doc["tags"]),
		"updated":               stringValue(doc["updated"]),
	}
}

func optionalIntValue(value any) any {
	switch current := value.(type) {
	case nil:
		return nil
	case int:
		return current
	case int64:
		return int(current)
	case int32:
		return int(current)
	case float64:
		if current == float64(int(current)) {
			return int(current)
		}
	case string:
		trimmed := strings.TrimSpace(current)
		if trimmed == "" {
			return nil
		}
		if parsed, err := strconv.Atoi(trimmed); err == nil {
			return parsed
		}
	}
	return nil
}

// collectValidationIssues runs the vault validation `tusker validate` and
// `tusker check` report: errors and warnings after the advisory demotion, the
// note count and the event count.
func collectValidationIssues(vaultPath string, args Args) (errs, warns []Issue, noteCount, eventCount int, err error) {
	notes, err := listAllNotes(vaultPath)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	idx := v7IndexFromNotes(notes)
	docGraphIssues, err := docgraph.ValidateRepository(v7RepoRoot(vaultPath))
	if err != nil {
		return nil, nil, 0, 0, err
	}
	docsMapIssues, err := docgraph.CheckDocsMapFresh(v7RepoRoot(vaultPath))
	if err != nil {
		return nil, nil, 0, 0, err
	}
	docGraphIssues = append(docGraphIssues, docsMapIssues...)
	epicAcronyms := map[string]struct{}{}
	noteIDs := map[string]struct{}{}
	idToRecordID := map[string]string{}
	recordIDs := map[string]struct{}{}
	for _, note := range notes {
		if stringField(note.Data, "type") == "epic" {
			epicAcronyms[stringField(note.Data, "id")] = struct{}{}
		}
		if id := stringField(note.Data, "id"); id != "" {
			noteIDs[id] = struct{}{}
		}
		if id := stringField(note.Data, "id"); id != "" && stringField(note.Data, "record_id") != "" {
			idToRecordID[id] = stringField(note.Data, "record_id")
		}
		if recordID := stringField(note.Data, "record_id"); recordID != "" {
			recordIDs[recordID] = struct{}{}
		}
	}
	for _, current := range docGraphIssues {
		errs = append(errs, issue(current.Code, current.Message, current.Path, "", nil))
	}
	if docOpeningIssues, err := validateCanonicalDocOpenings(v7RepoRoot(vaultPath)); err != nil {
		return nil, nil, 0, 0, err
	} else {
		warns = append(warns, docOpeningIssues...)
	}
	if specUpdateIssues, err := validateLockedSpecUpdates(v7RepoRoot(vaultPath), vaultPath, notes); err != nil {
		return nil, nil, 0, 0, err
	} else {
		classifyLockedSpecUpdateIssues(specUpdateIssues, &errs, &warns)
	}
	v7SkillErrs, v7SkillWarns := validateV7SkillKnowledgeWithNotes(vaultPath, notes)
	errs = append(errs, v7SkillErrs...)
	warns = append(warns, v7SkillWarns...)
	warns = append(warns, validateV7FeedbackNotes(vaultPath)...)
	warns = append(warns, validateV7FeedbackSignals(vaultPath)...)
	errs = append(errs, validateCollisionProneNamespaces(vaultPath)...)
	idToPaths := map[string][]string{}
	idCollisionLabels := map[string]string{}
	publishPathToPaths := map[string][]string{}
	for _, note := range notes {
		id := stringField(note.Data, "id")
		if id != "" {
			idToPaths[id] = append(idToPaths[id], note.RelativePath)
			idCollisionLabels[id] = id
		}
		if stringField(note.Data, "type") == "doc" && boolField(note.Data, "publish") {
			publishPath := strings.TrimSpace(stringField(note.Data, "publish_path"))
			if publishPath != "" {
				publishPathToPaths[publishPath] = append(publishPathToPaths[publishPath], note.RelativePath)
			}
		}
		abs, _ := filepath.Abs(note.AbsolutePath)
		root, _ := filepath.Abs(vaultPath)
		if abs != root && !strings.HasPrefix(abs, root+string(filepath.Separator)) {
			errs = append(errs, issue(errorPathEscape, fmt.Sprintf(`file "%s" resolves outside vault root`, note.RelativePath), note.RelativePath, "", map[string]any{"absolute": abs, "root": root}))
		}
	}
	for id, paths := range idToPaths {
		if len(paths) > 1 {
			label := firstNonEmpty(idCollisionLabels[id], id)
			hint := "rename one file or change one id; ids must be unique"
			if v7MixedLayoutTaskIDCollision(paths) {
				hint = fmt.Sprintf("mixed V5/V7 task collision: keep exactly one %s; move or rename the legacy tusker/epics/** task, or rename .tusker/work/tasks/%s.md and update links before rerunning `tusker check --only validate`", label, label)
			}
			errs = append(errs, issue(errorIDCollision, fmt.Sprintf(`id "%s" declared in %d files: %s`, label, len(paths), strings.Join(paths, ", ")), paths[0], hint, map[string]any{"id": label, "paths": paths}))
		}
	}
	for publishPath, paths := range publishPathToPaths {
		if len(paths) > 1 {
			errs = append(errs, issue(errorPublishPathCollision, fmt.Sprintf(`publish_path "%s" declared in %d files: %s`, publishPath, len(paths), strings.Join(paths, ", ")), paths[0], "published doc routes must be unique vault-wide", map[string]any{"publish_path": publishPath, "paths": paths}))
		}
	}
	for _, note := range notes {
		noteErrs, noteWarns := validateNote(note, validationContext{
			RelativePath: note.RelativePath,
			Basename:     filepath.Base(note.AbsolutePath),
			VaultPath:    vaultPath,
			EpicAcronyms: epicAcronyms,
			NoteIDs:      noteIDs,
			IDToRecordID: idToRecordID,
			RecordIDs:    recordIDs,
			V7Index:      &idx,
		})
		errs = append(errs, noteErrs...)
		warns = append(warns, noteWarns...)
	}
	warns = append(warns, validateV7SpecTraceability(vaultPath, notes)...)
	errs = append(errs, validateUnbuiltDecisions(vaultPath, notes)...)
	eventErrs, eventWarns, eventCount := validateV7Events(vaultPath)
	errs = append(errs, eventErrs...)
	warns = append(warns, eventWarns...)
	generatedErrs, generatedWarns := validateV7GeneratedDashboardsWithIndex(vaultPath, idx)
	errs = append(errs, generatedErrs...)
	warns = append(warns, generatedWarns...)
	attachmentErrs, attachmentWarns := validateV7AttachmentsPolicy(vaultPath)
	errs = append(errs, attachmentErrs...)
	warns = append(warns, attachmentWarns...)
	if args.Bool("branch-policy") {
		branchErrs, branchWarns := validateV7BranchPolicy(vaultPath, args)
		errs = append(errs, branchErrs...)
		warns = append(warns, branchWarns...)
	}
	if args.Bool("dispatchable") {
		errs = append(errs, validateV7DispatchableTasksWithIndex(vaultPath, idx)...)
	}
	specErrs, specWarns := validateSpecCapsules(vaultPath)
	errs = append(errs, specErrs...)
	warns = append(warns, specWarns...)
	if scope := strings.TrimSpace(args.String("path")); scope != "" {
		errs = filterValidationIssuesByPath(errs, scope)
		warns = filterValidationIssuesByPath(warns, scope)
	}
	if epic := strings.ToUpper(strings.TrimSpace(args.String("epic"))); epic != "" {
		errs = filterValidationIssuesByEpic(errs, epic)
		warns = filterValidationIssuesByEpic(warns, epic)
	}
	if !args.Bool("strict") {
		errs, warns = demoteAdvisoryIssues(errs, warns)
	}
	return errs, warns, len(notes), eventCount, nil
}

func validateCmd(args Args) (int, error) {
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return 0, err
	}
	if args.Bool("branch-policy-only") {
		errs, warns := validateV7BranchPolicy(vaultPath, args)
		if args.Bool("json") {
			emitJSON(map[string]any{
				"ok":       len(errs) == 0,
				"counts":   map[string]any{"errors": len(errs), "warnings": len(warns)},
				"errors":   errs,
				"warnings": warns,
			})
			if len(errs) > 0 {
				return 1, nil
			}
			return 0, nil
		}
		if len(warns) > 0 {
			fmt.Println("Warnings:")
			for _, warning := range warns {
				fmt.Printf("- %s\n", formatIssue(warning))
			}
		}
		if len(errs) > 0 {
			fmt.Println("Errors:")
			for _, current := range errs {
				fmt.Printf("- %s\n", formatIssue(current))
			}
			return 1, nil
		}
		if !args.Bool("quiet") {
			fmt.Println("Branch policy validation passed.")
		}
		return 0, nil
	}
	errs, warns, noteCount, eventCount, err := collectValidationIssues(vaultPath, args)
	if err != nil {
		return 0, err
	}
	if args.Bool("json") {
		emitJSON(map[string]any{
			"ok":       len(errs) == 0,
			"counts":   map[string]any{"notes": noteCount, "events": eventCount, "errors": len(errs), "warnings": len(warns)},
			"errors":   errs,
			"warnings": warns,
		})
		if len(errs) > 0 {
			return 1, nil
		}
		return 0, nil
	}
	reportIssues(errs, warns)
	if len(errs) > 0 {
		return 1, nil
	}
	if !args.Bool("quiet") && activeCheckCollector == nil {
		fmt.Printf("Validation passed for %d notes and %d events.\n", noteCount, eventCount)
	}
	return 0, nil
}

func v7MixedLayoutTaskIDCollision(paths []string) bool {
	hasV7Task := false
	hasLegacyTask := false
	for _, path := range paths {
		normalized := filepath.ToSlash(path)
		if strings.Contains(normalized, "work/tasks/") {
			hasV7Task = true
		}
		if strings.Contains(normalized, "epics/") && !strings.Contains(normalized, "work/epics/") {
			hasLegacyTask = true
		}
	}
	return hasV7Task && hasLegacyTask
}

func filterValidationIssuesByPath(issues []Issue, scope string) []Issue {
	scope = filepath.ToSlash(strings.TrimPrefix(filepath.Clean(scope), "./"))
	var filtered []Issue
	for _, current := range issues {
		path := filepath.ToSlash(strings.TrimPrefix(filepath.Clean(current.Path), "./"))
		if path == scope || strings.HasPrefix(path, strings.TrimSuffix(scope, "/")+"/") {
			filtered = append(filtered, current)
		}
	}
	return filtered
}

func filterValidationIssuesByEpic(issues []Issue, epic string) []Issue {
	needle := strings.ToUpper(epic) + "-"
	var filtered []Issue
	for _, current := range issues {
		if strings.Contains(strings.ToUpper(current.Path), needle) || strings.Contains(strings.ToUpper(current.Message), needle) {
			filtered = append(filtered, current)
		}
	}
	return filtered
}

func classifyLockedSpecUpdateIssues(issues []Issue, errs, warns *[]Issue) {
	for _, current := range issues {
		if current.Code == "SPEC_UPDATES_PENDING" {
			// A linked doc-update task is an explicit plan, so keep the
			// unfinished work visible without failing the whole validation.
			*warns = append(*warns, current)
			continue
		}
		// A missing target or an unlanded target without a linked task
		// violates the locked contract; validation must fail closed.
		*errs = append(*errs, current)
	}
}

func validateSpecCapsules(vaultPath string) ([]Issue, []Issue) {
	repoRoot := filepath.Dir(vaultPath)
	specsDir := filepath.Join(repoRoot, ".tusker", "specs")
	entries, err := os.ReadDir(specsDir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return []Issue{issue(errorInvalidField, "could not read specs for capsule validation: "+err.Error(), filepath.ToSlash(filepath.Join(".tusker", "specs")), "", nil)}, nil
	}
	var errors, warnings []Issue
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		path := filepath.Join(specsDir, entry.Name())
		rel, relErr := filepath.Rel(repoRoot, path)
		if relErr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		if !capsuleRequiredForSpecPath(rel) {
			continue
		}
		raw, err := readText(path)
		if err != nil {
			errors = append(errors, issue(errorInvalidField, "could not read spec for capsule validation: "+err.Error(), rel, "", nil))
			continue
		}
		data, body, err := parseFrontmatter(raw)
		if err != nil {
			errors = append(errors, issue(errorInvalidField, "could not parse spec frontmatter: "+err.Error(), rel, "", nil))
			continue
		}
		validateCapsule(Note{AbsolutePath: path, RelativePath: rel, Data: data, Body: body}, vaultPath, rel, true, &errors, &warnings)
	}
	return errors, warnings
}

type listRecord struct {
	Note        Note
	VaultPath   string
	Project     string
	ActiveLease *v7LeaseRecord
}

// listNotesCmd lists vault notes (tasks, epics, waves, docs). `tusker list`
// routes here for the tasks and epics kinds; see listCmd in show_list_cmd.go.
func listNotesCmd(args Args) error {
	if args.String("project") != "" {
		args["all-projects"] = "true"
	}
	records, err := collectListRecords(args)
	if err != nil {
		return err
	}
	noteType := strings.TrimSpace(args.String("type"))
	readyOnly := args.Bool("ready")
	runningOnly := args.Bool("running")
	reviewOnly := args.Bool("review")
	mineOnly := args.Bool("mine")
	epic := strings.ToUpper(args.String("epic"))
	positionalEpic := strings.ToUpper(strings.TrimSpace(args.String("_pos0")))
	if positionalEpic != "" {
		if strings.Contains(args.String("_pos"), "\n") {
			return tuskerError(errorInvalidArg, "tusker list accepts at most one positional epic")
		}
		if epic != "" && epic != positionalEpic {
			return tuskerError(errorInvalidArg, fmt.Sprintf("positional epic %s conflicts with --epic %s", positionalEpic, epic))
		}
		epic = positionalEpic
	}
	status := args.String("status")
	if reviewOnly {
		if status != "" && status != "review" {
			return tuskerError(errorInvalidArg, "--review cannot be combined with --status "+status)
		}
		status = "review"
	}
	waveID := strings.ToUpper(strings.TrimSpace(args.String("wave")))
	if waveID != "" && !v7WaveIDPattern.MatchString(waveID) {
		return tuskerError(errorInvalidArg, "invalid V7 wave id: "+waveID)
	}
	assignee := args.String("assignee")
	owner := strings.TrimSpace(args.String("owner"))
	dormantOnly := args.Bool("dormant")
	openOnly := args.Bool("open") || dormantOnly
	closedOnly := args.Bool("closed")
	runnableOnly := args.Bool("runnable") || readyOnly
	format := strings.ToLower(strings.TrimSpace(args.String("format")))
	if format == "" {
		format = "table"
	}
	if format != "table" && format != "ids" {
		return tuskerError(errorInvalidArg, `--format must be "table" or "ids"`, withContext(map[string]any{"arg": "--format", "value": format}))
	}
	if positionalEpic != "" {
		if noteType == "" {
			noteType = "task"
		}
		if noteType == "task" && !openOnly && !closedOnly && status == "" && !args.Bool("all") {
			openOnly = true
		}
	}
	if noteType == "" {
		if readyOnly || runningOnly || reviewOnly || mineOnly || runnableOnly || openOnly || closedOnly || dormantOnly || status != "" || assignee != "" || owner != "" || waveID != "" {
			noteType = "task"
		} else if !args.Bool("json") && format == "table" {
			// Bare `tusker list` (and bare `tusker status`) is the epic table;
			// `tusker list tasks` is the open-task view.
			noteType = "epic"
		}
	}
	if noteType != "" {
		if _, ok := makeSet("epic", "task", "wave", "doc", "note")[noteType]; !ok {
			return tuskerError(errorInvalidArg, fmt.Sprintf(`--type must be one of epic, task, wave, doc, note; got "%s"`, noteType), withContext(map[string]any{"arg": "--type", "value": noteType}))
		}
	}
	limit := atoiSafe(args.String("limit"))
	if limit < 0 {
		limit = 0
	}
	if openOnly && closedOnly {
		return tuskerError(errorInvalidArg, "--open and --closed cannot be combined")
	}
	if args.String("status") != "" && (openOnly || closedOnly) {
		return tuskerError(errorInvalidArg, "--status cannot be combined with --open or --closed")
	}
	taskCounts := taskCountsByScopedRecords(records)
	waveMembers := listWaveMemberKeys(records, waveID)
	hiddenClosed := map[string]int{}
	// Bare `list tasks` in text mode shows what can be picked up now: ready,
	// review and rework, by priority. Everything else is counted in the footer.
	actionable := noteType == "task" && args["_implicit_open"] != "" && !args.Bool("json") && format == "table" &&
		epic == "" && waveID == "" && status == "" && assignee == "" && owner == "" && !runnableOnly && !runningOnly && !mineOnly
	hiddenOpen := map[string]int{}
	// Dormant tasks (open, untouched lifecycle.dormant_days) stay out of the
	// open views behind one footer line; --dormant lists only them, --all and
	// an explicit --status show them in place.
	hideDormant := !dormantOnly && !args.Bool("all") && status == "" && !closedOnly
	hiddenDormant := 0
	now := time.Now().UTC()
	lifecycleByVault := map[string]lifecycleConfig{}
	lifecycleOf := func(record listRecord) lifecycleConfig {
		cfg, ok := lifecycleByVault[record.VaultPath]
		if !ok {
			cfg = loadLifecycleConfig(record.VaultPath)
			lifecycleByVault[record.VaultPath] = cfg
		}
		return cfg
	}
	var rows []listRecord
	for _, record := range records {
		note := record.Note
		currentType := noteListKind(note.Data)
		if noteType != "" && currentType != noteType {
			continue
		}
		if epic != "" {
			e := stringField(note.Data, "id")
			if currentType != "epic" {
				e = wikiTarget(note.Data["epic"])
			}
			if e != epic {
				continue
			}
			if noteType == "" && (openOnly || closedOnly) && currentType == "epic" {
				continue
			}
		}
		if status != "" && stringField(note.Data, "status") != status {
			continue
		}
		if waveID != "" {
			if currentType != "task" {
				continue
			}
			taskID := stringField(note.Data, "id")
			if stringField(note.Data, "wave") != waveID && !waveMembers[scopedTaskKey(record.Project, taskID)] {
				continue
			}
		}
		if openOnly && !isOpenWorkStatus(stringField(note.Data, "status")) {
			if currentType == "task" {
				hiddenClosed[strings.ToLower(strings.TrimSpace(stringField(note.Data, "status")))]++
			}
			continue
		}
		if closedOnly && isOpenWorkStatus(stringField(note.Data, "status")) {
			continue
		}
		if currentType == "task" && (hideDormant || dormantOnly) {
			dormant := taskDormant(note.Data, now, lifecycleOf(record))
			if dormant && hideDormant {
				hiddenDormant++
				continue
			}
			if dormantOnly && !dormant {
				continue
			}
		}
		if actionable && !listActionableStatus(stringField(note.Data, "status")) {
			hiddenOpen[strings.ToLower(strings.TrimSpace(stringField(note.Data, "status")))]++
			continue
		}
		if runnableOnly && !isV7RunnableAgentTask(note) {
			continue
		}
		if runningOnly && record.ActiveLease == nil {
			continue
		}
		if mineOnly && !listRecordMatchesMine(record) {
			continue
		}
		if assignee != "" && stringField(note.Data, "assignee") != assignee {
			continue
		}
		if owner != "" && stringField(note.Data, "next_owner") != owner && stringField(note.Data, "assignee") != owner {
			continue
		}
		rows = append(rows, record)
	}
	sortListRecords(rows)
	if actionable {
		sortActionableRows(rows)
	}
	totalRows := len(rows)
	truncated := 0
	// Text lists of tasks stop at 20 rows unless --limit says otherwise; JSON
	// and --format ids stay unbounded by default.
	capHit := false
	if _, given := args["limit"]; !given && limit == 0 && noteType != "epic" && !args.Bool("json") && format == "table" {
		limit, capHit = 20, true
	}
	var cutRows []listRecord
	if limit > 0 && len(rows) > limit {
		truncated = len(rows) - limit
		cutRows = rows[limit:]
		rows = rows[:limit]
	}
	if args.Bool("json") {
		items := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			note := row.Note
			currentType := noteListKind(note.Data)
			item := map[string]any{
				"id":            stringField(note.Data, "id"),
				"title":         stringField(note.Data, "title"),
				"type":          currentType,
				"status":        stringField(note.Data, "status"),
				"readiness":     stringField(note.Data, "readiness"),
				"next_owner":    stringField(note.Data, "next_owner"),
				"record_id":     stringField(note.Data, "record_id"),
				"wave":          stringField(note.Data, "wave"),
				"work_revision": intField(note.Data, "work_revision"),
				"epic": func() string {
					if currentType == "epic" {
						return stringField(note.Data, "id")
					}
					return wikiTarget(note.Data["epic"])
				}(),
				"assignee": stringField(note.Data, "assignee"),
				"risk":     stringField(note.Data, "risk"),
				"priority": stringField(note.Data, "priority"),
				"path":     note.RelativePath,
				"updated":  firstNonEmpty(stringField(note.Data, "updated_at"), stringField(note.Data, "updated")),
				"project":  row.Project,
				"capsule":  capsulePayload(note),
			}
			if currentType == "task" {
				touched, ok := taskLastTouched(note.Data)
				item["last_touched"] = formatTouched(touched, ok)
				item["lifecycle"] = taskLifecycle(note.Data, now, lifecycleOf(row))
				if reason := stringField(note.Data, "park_reason"); reason != "" {
					item["park_reason"] = reason
				}
			}
			if row.ActiveLease != nil {
				item["running"] = true
				item["lease_owner"] = row.ActiveLease.Owner
				item["lease_id"] = row.ActiveLease.ID
			}
			if currentType == "epic" {
				id := stringField(note.Data, "id")
				item["summary"] = listEpicSummary(note)
				item["counts"] = epicTaskCount(taskCounts, scopedEpicKey(row.Project, id))
			}
			if capsule := v7CapsuleMap(note); len(capsule) > 0 {
				item["capsule"] = capsule
			}
			items = append(items, item)
		}
		payload := map[string]any{"ok": true, "count": len(items), "total": totalRows, "truncated": truncated, "items": items}
		if len(hiddenClosed) > 0 {
			payload["hidden_closed"] = hiddenClosed
		}
		if hiddenDormant > 0 {
			payload["hidden_dormant"] = hiddenDormant
		}
		emitJSON(payload)
		return nil
	}
	if format == "ids" {
		for _, row := range rows {
			fmt.Println(stringField(row.Note.Data, "id"))
		}
		return nil
	}
	if len(rows) > 0 {
		fmt.Print(renderListRows(rows, taskCounts, args))
	}
	if len(rows) == 0 && !args.Bool("quiet") {
		if args.String("type") == "" && noteType == "epic" && epic == "" && args.String("project") == "" {
			fmt.Println("No epics in this vault (try --type task).")
		} else {
			fmt.Println("(no matches)")
		}
	}
	if !args.Bool("quiet") {
		if note := listMoreFooter(cutRows, hiddenOpen, capHit || actionable); note != "" {
			fmt.Println(note)
		}
		if !actionable {
			if note := hiddenClosedFooter(hiddenClosed); note != "" {
				fmt.Println(note)
			}
		}
		if hiddenDormant > 0 {
			cfg := defaultLifecycleConfig()
			if len(records) > 0 {
				cfg = lifecycleOf(records[0])
			}
			fmt.Println(dormantFooter(hiddenDormant, cfg, "--dormant"))
		}
	}
	return nil
}

func listActionableStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "ready", "review", "rework":
		return true
	}
	return false
}

// sortActionableRows orders the default task view by priority, then review
// before rework before ready, then ID.
func sortActionableRows(rows []listRecord) {
	sort.SliceStable(rows, func(i, j int) bool {
		left, right := rows[i].Note, rows[j].Note
		if lp, rp := priorityRank(stringField(left.Data, "priority")), priorityRank(stringField(right.Data, "priority")); lp != rp {
			return lp < rp
		}
		if ls, rs := listStatusRank(stringField(left.Data, "status")), listStatusRank(stringField(right.Data, "status")); ls != rs {
			return ls < rs
		}
		return stringField(left.Data, "id") < stringField(right.Data, "id")
	})
}

// listMoreFooter names what a list left out, by status, and the exact flags
// that show it: `+104 ready, 291 backlog, 12 idea: --status <s> --limit <n>`.
func listMoreFooter(cut []listRecord, hidden map[string]int, tasks bool) string {
	counts := map[string]int{}
	for _, row := range cut {
		counts[strings.ToLower(strings.TrimSpace(stringField(row.Note.Data, "status")))]++
	}
	for status, n := range hidden {
		counts[status] += n
	}
	if len(counts) == 0 {
		return ""
	}
	var statuses []string
	for status := range counts {
		statuses = append(statuses, status)
	}
	sort.Slice(statuses, func(i, j int) bool {
		li, lj := listStatusRank(statuses[i]), listStatusRank(statuses[j])
		if li != lj {
			return li < lj
		}
		return statuses[i] < statuses[j]
	})
	parts := make([]string, 0, len(statuses))
	for _, status := range statuses {
		parts = append(parts, fmt.Sprintf("%d %s", counts[status], fallback(status, "-")))
	}
	flags := "--status <s> --limit <n>"
	if !tasks {
		flags = "--limit <n>"
	}
	return "+" + strings.Join(parts, ", ") + ": " + flags
}

// hiddenClosedFooter says how many closed tasks the default open-only view
// left out, so an empty or short list is never mistaken for "no history".
func hiddenClosedFooter(hidden map[string]int) string {
	var parts []string
	for _, status := range []string{"done", "cancelled", "superseded"} {
		if n := hidden[status]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, status))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ") + " hidden, --all to show"
}

func listEpicSummary(note Note) string {
	if summary := strings.TrimSpace(stringField(note.Data, "summary")); summary != "" {
		return summary
	}
	return firstListParagraph(sectionContent(note.Body, "## Thesis"))
}

func firstListParagraph(value string) string {
	var lines []string
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(lines) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "<!--") {
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, " ")
}

// renderListRows prints one row per record, single-spaced and unpadded:
// `ID status prio title` for tasks and `ACR n open/n done title` for epics.
// Titles are never shortened.
func renderListRows(rows []listRecord, taskCounts map[string]map[string]int, args Args) string {
	var out strings.Builder
	showProject := args.Bool("all-projects")
	for _, row := range rows {
		note := row.Note
		id := stringField(note.Data, "id")
		var cells []string
		if showProject && row.Project != "" {
			cells = append(cells, row.Project)
		}
		if noteListKind(note.Data) == "epic" {
			counts := epicTaskCount(taskCounts, scopedEpicKey(row.Project, id))
			cells = append(cells, id, fmt.Sprintf("%d open/%d done", counts["open"], counts["done"]))
			if status := strings.TrimSpace(stringField(note.Data, "status")); status != "" && status != "ready" {
				cells = append(cells, "["+status+"]")
			}
		} else {
			cells = append(cells, id, fallback(stringField(note.Data, "status"), "-"), fallback(stringField(note.Data, "priority"), "-"))
			if row.ActiveLease != nil {
				cells = append(cells, "running:"+fallback(row.ActiveLease.Owner, "active"))
			}
		}
		cells = append(cells, strings.Join(strings.Fields(stringField(note.Data, "title")), " "))
		out.WriteString(strings.Join(cells, " "))
		out.WriteByte('\n')
	}
	return out.String()
}

func minInt(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func collectListRecords(args Args) ([]listRecord, error) {
	if args.Bool("all-projects") {
		projects, err := registeredProjectLoads(args.String("project"), registeredProjectLoadOptions{Notes: true})
		if err != nil {
			return nil, err
		}
		var out []listRecord
		for _, project := range projects {
			activeLeases := activeV7LeasesByTask(project.Project.VaultRoot)
			label := registeredProjectLabel(project.Project)
			for _, note := range project.Notes {
				record := listRecord{Note: note, VaultPath: project.Project.VaultRoot, Project: label}
				if lease, ok := activeLeases[stringField(note.Data, "id")]; ok {
					record.ActiveLease = &lease
				}
				out = append(out, record)
			}
		}
		return out, nil
	}
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return nil, err
	}
	notes, err := listAllNotes(vaultPath)
	if err != nil {
		return nil, err
	}
	activeLeases := activeV7LeasesByTask(vaultPath)
	project := filepath.Base(filepath.Dir(vaultPath))
	out := make([]listRecord, 0, len(notes))
	for _, note := range notes {
		record := listRecord{Note: note, VaultPath: vaultPath, Project: project}
		if lease, ok := activeLeases[stringField(note.Data, "id")]; ok {
			record.ActiveLease = &lease
		}
		out = append(out, record)
	}
	return out, nil
}

func activeV7LeasesByTask(vaultPath string) map[string]v7LeaseRecord {
	out := map[string]v7LeaseRecord{}
	leases, err := loadV7Leases(vaultPath)
	if err != nil {
		return out
	}
	now := time.Now().UTC()
	for _, lease := range leases {
		if lease.Status != "active" || v7LeaseExpired(lease, now) {
			continue
		}
		out[lease.Task] = lease
	}
	return out
}

func listRecordMatchesMine(record listRecord) bool {
	actor := defaultActorName()
	agentOwner := "agent:" + actor
	data := record.Note.Data
	for _, value := range []string{
		stringField(data, "next_owner"),
		stringField(data, "assignee"),
	} {
		if value == actor || value == agentOwner {
			return true
		}
	}
	if record.ActiveLease != nil && (record.ActiveLease.Owner == actor || record.ActiveLease.Owner == agentOwner) {
		return true
	}
	return false
}

func sortListRecords(rows []listRecord) {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Project != rows[j].Project {
			return rows[i].Project < rows[j].Project
		}
		left := rows[i].Note
		right := rows[j].Note
		leftType := noteListKind(left.Data)
		rightType := noteListKind(right.Data)
		if leftType != rightType {
			return listTypeRank(leftType) < listTypeRank(rightType)
		}
		if leftType == "task" {
			leftStatus := listStatusRank(stringField(left.Data, "status"))
			rightStatus := listStatusRank(stringField(right.Data, "status"))
			if leftStatus != rightStatus {
				return leftStatus < rightStatus
			}
			leftPriority := priorityRank(stringField(left.Data, "priority"))
			rightPriority := priorityRank(stringField(right.Data, "priority"))
			if leftPriority != rightPriority {
				return leftPriority < rightPriority
			}
		}
		return stringField(left.Data, "id") < stringField(right.Data, "id")
	})
}

func epicTaskCount(counts map[string]map[string]int, epic string) map[string]int {
	if counts[epic] != nil {
		return counts[epic]
	}
	return map[string]int{"open": 0, "done": 0, "closed": 0, "total": 0}
}

func taskCountsByScopedRecords(records []listRecord) map[string]map[string]int {
	counts := map[string]map[string]int{}
	for _, record := range records {
		note := record.Note
		if noteListKind(note.Data) != "task" {
			continue
		}
		epic := wikiTarget(note.Data["epic"])
		if epic == "" {
			epic = stringField(note.Data, "epic")
		}
		if epic == "" {
			continue
		}
		key := scopedEpicKey(record.Project, epic)
		if counts[key] == nil {
			counts[key] = map[string]int{"open": 0, "done": 0, "closed": 0, "total": 0}
		}
		counts[key]["total"]++
		if isOpenWorkStatus(stringField(note.Data, "status")) {
			counts[key]["open"]++
		} else {
			counts[key]["closed"]++
		}
		if stringField(note.Data, "status") == "done" {
			counts[key]["done"]++
		}
	}
	return counts
}

func listWaveMemberKeys(records []listRecord, waveID string) map[string]bool {
	out := map[string]bool{}
	if waveID == "" {
		return out
	}
	for _, record := range records {
		if noteListKind(record.Note.Data) != "wave" || stringField(record.Note.Data, "id") != waveID {
			continue
		}
		for _, taskID := range normalizeList(record.Note.Data["members"]) {
			out[scopedTaskKey(record.Project, taskID)] = true
		}
	}
	return out
}

func scopedEpicKey(project, epic string) string {
	return project + "\x00" + epic
}

func scopedTaskKey(project, taskID string) string {
	return project + "\x00" + taskID
}

func noteListKind(data map[string]any) string {
	if legacyType := stringField(data, "type"); legacyType != "" {
		return legacyType
	}
	return effectiveV7Kind(data)
}

func sortTaskMapsForProgressiveList(tasks []map[string]any) {
	sort.SliceStable(tasks, func(i, j int) bool {
		leftStatus := listStatusRank(stringValue(tasks[i]["status"]))
		rightStatus := listStatusRank(stringValue(tasks[j]["status"]))
		if leftStatus != rightStatus {
			return leftStatus < rightStatus
		}
		leftPriority := priorityRank(stringValue(tasks[i]["priority"]))
		rightPriority := priorityRank(stringValue(tasks[j]["priority"]))
		if leftPriority != rightPriority {
			return leftPriority < rightPriority
		}
		return stringValue(tasks[i]["id"]) < stringValue(tasks[j]["id"])
	})
}

func listTypeRank(noteType string) int {
	switch noteType {
	case "epic":
		return 0
	case "wave":
		return 1
	case "task":
		return 2
	case "doc":
		return 3
	default:
		return 4
	}
}

func listStatusRank(status string) int {
	order := []string{"active", "review", "rework", "ready", "blocked", "backlog", "draft", "done", "cancelled", "archived", "superseded", "deprecated"}
	for i, value := range order {
		if strings.EqualFold(status, value) {
			return i
		}
	}
	return len(order)
}

func isOpenWorkStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "done", "cancelled", "archived", "superseded", "deprecated":
		return false
	default:
		return true
	}
}

func compactTaskMeta(task map[string]any) string {
	var parts []string
	for _, key := range []string{"status", "priority", "risk"} {
		if value := stringValue(task[key]); value != "" {
			parts = append(parts, value)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func writeVaultReadme(vaultPath string, epics, tasks, docs []map[string]any, generatedAt string) error {
	readmePath := filepath.Join(vaultPath, "README.md")
	legacyPath := filepath.Join(vaultPath, "EPICS.md")
	overviewBody := readmeDefaultOverview
	if fileExists(readmePath) {
		existing, err := readText(readmePath)
		if err != nil {
			return err
		}
		begin := strings.Index(existing, readmeOverviewBegin)
		end := strings.Index(existing, readmeOverviewEnd)
		if begin == -1 || end == -1 || end <= begin {
			fmt.Fprintf(os.Stderr, "Skipping vault README regen: %s exists without tusker overview markers. Rename it or add <!-- tusker:overview:begin --> / <!-- tusker:overview:end --> to enable regeneration.\n", readmePath)
			return nil
		}
		extracted := strings.TrimSpace(existing[begin+len(readmeOverviewBegin) : end])
		if extracted != "" {
			overviewBody = extracted
		}
	}
	statusOrder := []string{"active", "blocked", "review", "rework", "ready", "backlog", "draft", "done", "cancelled"}
	groups := map[string][]map[string]any{}
	for _, status := range statusOrder {
		groups[status] = []map[string]any{}
	}
	for _, epic := range epics {
		status := stringValue(epic["status"])
		if _, ok := groups[status]; !ok {
			status = "intake"
		}
		groups[status] = append(groups[status], epic)
	}
	today := generatedAt[:10]
	var lines []string
	lines = append(lines,
		"---",
		`title: "Overview"`,
		`type: "note"`,
		fmt.Sprintf(`created: "%s"`, today),
		fmt.Sprintf(`updated: "%s"`, today),
		`tags: ["tusker-generated"]`,
		"---",
		"",
		"# Project overview",
		"",
		readmeOverviewBegin,
		"",
		overviewBody,
		"",
		readmeOverviewEnd,
		"",
		"---",
		"",
		"# Epic roster",
		"",
		fmt.Sprintf("_Auto-generated %s. This top-level roster intentionally shows epics only. Run `tusker list --type epic` for the live terminal view, then drill into one epic with `tusker list --epic <ACR> --type task --open`._", generatedAt),
		"",
		`Agents: use this page only to choose the right epic. Do not read every task file. Pick the epic whose summary best matches; if nothing fits and the work will outlive one task, propose a new epic with `+"`tusker new epic --acronym <ACR> --title \"<name>\" --summary \"...\"`"+`.`,
		"",
	)
	anyRendered := false
	for _, status := range statusOrder {
		bucket := groups[status]
		if len(bucket) == 0 {
			continue
		}
		anyRendered = true
		lines = append(lines, "## "+capitalize(status), "")
		sort.Slice(bucket, func(i, j int) bool { return stringValue(bucket[i]["id"]) < stringValue(bucket[j]["id"]) })
		for _, epic := range bucket {
			counts := epic["counts"].(map[string]int)
			summary := strings.TrimSpace(stringValue(epic["summary"]))
			if summary == "" {
				summary = "_(no summary — run `tusker new epic` with --summary or edit the epic note)_"
			}
			lines = append(lines,
				fmt.Sprintf("### [[%s]] — %s", stringValue(epic["id"]), stringValue(epic["title"])),
				"",
				"**Summary:** "+summary,
				"",
				fmt.Sprintf("**Counts:** %d task%s, %d bug task%s, %d doc%s (open: %d, done: %d)", counts["tasks"], plural(counts["tasks"]), counts["bug_tasks"], plural(counts["bug_tasks"]), counts["docs"], plural(counts["docs"]), counts["open"], counts["done"]),
				"",
				fmt.Sprintf("**Drill down:** `tusker list --epic %s --type task --open`.", stringValue(epic["id"])),
				"",
			)
		}
	}
	if !anyRendered {
		lines = append(lines, "_(no epics yet — create one with `tusker new epic --acronym <ACR> --title <title> --summary \"...\"`)_", "")
	}
	if err := writeText(readmePath, strings.Join(lines, "\n")); err != nil {
		return err
	}
	if fileExists(legacyPath) {
		_ = os.Remove(legacyPath)
	}
	return nil
}

func loadDashboardRuntime(vaultPath string) map[string]any {
	section := map[string]any{
		"state_root":   DefaultStateRoot(),
		"project_id":   "",
		"active_runs":  []map[string]any{},
		"tracked_runs": 0,
	}
	store, missing, err := openRuntimeStoreReadOnly(DefaultStateRoot())
	if err != nil || missing {
		return section
	}
	defer store.Close()
	projects, err := loadRegisteredProjects(store, registeredProjectLoadOptions{MetadataOnly: true})
	if err != nil {
		return section
	}
	absVault, err := filepath.Abs(vaultPath)
	if err != nil {
		absVault = vaultPath
	}
	projectIDs := map[string]struct{}{}
	for _, project := range projects {
		projectVault, err := filepath.Abs(project.Project.VaultRoot)
		if err != nil {
			projectVault = project.Project.VaultRoot
		}
		if projectVault == absVault {
			projectIDs[project.Project.ProjectID] = struct{}{}
			section["project_id"] = project.Project.ProjectID
		}
	}
	if len(projectIDs) == 0 {
		return section
	}
	runs, err := store.ListRuns()
	if err != nil {
		return section
	}
	activeRuns := []map[string]any{}
	trackedRuns := 0
	for _, run := range runs {
		if _, ok := projectIDs[run.ProjectID]; !ok {
			continue
		}
		trackedRuns++
		switch LeaseState(run.LeaseState) {
		case LeaseStateClaimed, LeaseStateRunning, LeaseStateRetryQueued, LeaseStateInterrupted:
			activeRuns = append(activeRuns, map[string]any{
				"item_id":        run.ItemID,
				"runner":         run.Runner,
				"lease_state":    run.LeaseState,
				"session_ref":    run.SessionRef,
				"started_at":     run.StartedAt,
				"updated_at":     run.UpdatedAt,
				"workspace_path": run.WorkspacePath,
				"raw_log_path":   run.RawLogPath,
			})
		}
	}
	sort.Slice(activeRuns, func(i, j int) bool {
		return stringValue(activeRuns[i]["item_id"]) < stringValue(activeRuns[j]["item_id"])
	})
	section["active_runs"] = activeRuns
	section["tracked_runs"] = trackedRuns
	return section
}

func anySlice(value any) []any {
	switch v := value.(type) {
	case []any:
		return v
	case []map[string]any:
		out := make([]any, 0, len(v))
		for _, item := range v {
			out = append(out, item)
		}
		return out
	default:
		return nil
	}
}

func buildAgentsSection(config *Config, activity map[string]int) map[string]any {
	out := map[string]any{}
	enabled := map[string]struct{}{}
	if config != nil {
		for _, name := range config.Agents.Enabled {
			enabled[name] = struct{}{}
			capValue, ok := config.Agents.Concurrency[name]
			if ok {
				out[name] = map[string]any{"enabled": true, "concurrency_cap": capValue, "active": activity[name]}
			} else {
				out[name] = map[string]any{"enabled": true, "concurrency_cap": nil, "active": activity[name]}
			}
		}
	}
	for name, count := range activity {
		if _, ok := out[name]; ok {
			continue
		}
		if _, ok := enabled[name]; ok {
			continue
		}
		out[name] = map[string]any{"enabled": false, "concurrency_cap": nil, "active": count, "orphaned": true}
	}
	return out
}
