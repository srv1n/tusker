package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tusker/internal/docgraph"
	serveassets "tusker/internal/serve"
)

const defaultServeAddr = "127.0.0.1:7420"
const serveSnapshotRunCap = 1000

// serveSnapshotLogging gates the per-build timing line. It is off for every
// CLI read (those lines landed in agents' context) and on for the long-running
// server, or anywhere with TUSKER_DEBUG=1.
var serveSnapshotLogging = false

func serveSnapshotLogf(format string, v ...any) {
	if serveSnapshotLogging || (os.Getenv("TUSKER_DEBUG") != "" && os.Getenv("TUSKER_DEBUG") != "0") {
		log.Printf(format, v...)
	}
}

func serveCmd(args Args) error {
	serveSnapshotLogging = true
	if deferred, err := serveDeferToIncumbentDaemon(args, DefaultStateRoot()); deferred || err != nil {
		return err
	}
	vaultPath, err := resolveVaultPath(args, false)
	if err != nil {
		return err
	}
	repoRoot := v7RepoRoot(vaultPath)
	addr, err := serveBindAddr(args)
	if err != nil {
		return err
	}
	dist, err := serveassets.DistFS()
	if err != nil {
		return err
	}
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		return err
	}
	defer store.Close()
	server := newServeServer(vaultPath, repoRoot, addr, store, dist)
	if raw := firstNonEmpty(args.String("by"), args.String("actor")); strings.TrimSpace(raw) != "" {
		actor, actorErr := v7AgentDefaultActor(Args{"by": raw}, "serve operator")
		if actorErr != nil {
			return actorErr
		}
		server.operatorActor = actor
	}
	server.requireCapability = true
	httpServer := serveHTTPServer(addr, server)
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "addr": addr, "vault": vaultPath})
	}
	if !args.Bool("quiet") {
		fmt.Printf("Serving Tusker on http://%s\n", addr)
	}
	err = httpServer.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func serveDeferToIncumbentDaemon(args Args, stateRoot string) (bool, error) {
	liveness := readDaemonLiveness(stateRoot, time.Now().UTC())
	if !liveness.Alive {
		return false, nil
	}
	addr := strings.TrimSpace(liveness.ServeAddr)
	if !liveness.ServeEnabled || addr == "" {
		if args.Bool("json") {
			emitJSON(map[string]any{"ok": true, "daemon_alive": true, "daemon_pid": liveness.PID, "serve_enabled": false})
			return true, nil
		}
		if !args.Bool("quiet") {
			fmt.Printf("Tusker daemon is running with embedded serve disabled (pid %d)\n", liveness.PID)
		}
		return true, nil
	}
	url := "http://" + addr
	if args.Bool("json") {
		emitJSON(map[string]any{"ok": true, "daemon_alive": true, "daemon_pid": liveness.PID, "serve_enabled": true, "addr": addr, "url": url})
		return true, nil
	}
	if !args.Bool("quiet") {
		fmt.Printf("Tusker daemon already serving on %s (pid %d)\n", url, liveness.PID)
	}
	return true, nil
}

func newServeServer(vaultPath, repoRoot, addr string, store *RuntimeStore, assets fs.FS) *serveServer {
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		// A server without a cryptographically random mutation capability must
		// never come up in a partially protected state.
		panic(fmt.Sprintf("generate serve mutation capability: %v", err))
	}
	return &serveServer{
		vaultPath:        vaultPath,
		repoRoot:         repoRoot,
		addr:             addr,
		store:            store,
		assets:           assets,
		operatorActor:    configuredServeOperatorActor(),
		stream:           newServeStreamBroker(),
		now:              func() time.Time { return time.Now().UTC() },
		snapshots:        map[string]*serveSnapshotEntry{},
		mutationToken:    base64.RawURLEncoding.EncodeToString(token),
		requestAdmission: make(chan struct{}, 128),
		streamAdmission:  make(chan struct{}, 32),
	}
}

// configuredServeOperatorActor accepts only an explicitly configured,
// qualified identity. It never falls back to USER or LOGNAME.
func configuredServeOperatorActor() string {
	raw := firstNonEmpty(os.Getenv("TUSKER_SERVE_OPERATOR"), os.Getenv("TUSKER_ACTOR"))
	actor, ok := normalizeV7ProposalActor(raw)
	if !ok {
		return ""
	}
	return actor
}

func serveHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		MaxHeaderBytes:    32 << 10,
		IdleTimeout:       60 * time.Second,
	}
}

func serveBindAddr(args Args) (string, error) {
	raw := strings.TrimSpace(firstNonEmpty(args.String("addr"), args.String("listen"), defaultServeAddr))
	if port := strings.TrimSpace(args.String("port")); port != "" && raw == defaultServeAddr {
		raw = "127.0.0.1:" + strings.TrimPrefix(port, ":")
	}
	return serveNormalizeAddr(raw)
}

func serveNormalizeAddr(raw string) (string, error) {
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		if strings.Count(raw, ":") == 0 {
			host = "127.0.0.1"
			port = raw
		} else {
			return "", tuskerError(errorInvalidArg, "invalid serve address: "+raw)
		}
	}
	if strings.TrimSpace(port) == "" {
		port = "7420"
	}
	if strings.TrimSpace(host) == "" {
		host = "127.0.0.1"
	}
	if !serveIsLoopbackHost(host) {
		return "", tuskerError(errorInvalidArg, "tusker serve only binds localhost addresses", withContext(map[string]any{"addr": raw}))
	}
	return net.JoinHostPort(host, port), nil
}

func serveIsLoopbackHost(host string) bool {
	normalized := strings.ToLower(strings.Trim(host, "[] "))
	if normalized == "localhost" {
		return true
	}
	ip := net.ParseIP(normalized)
	return ip != nil && ip.IsLoopback()
}

func serveMutationOriginRefusal(r *http.Request) string {
	if !serveRequestHostIsLoopback(r.Host) {
		return "refused mutation for non-loopback Host header"
	}
	for _, header := range []string{"Origin", "Referer"} {
		raw := strings.TrimSpace(r.Header.Get(header))
		if raw == "" {
			continue
		}
		if !serveSameOrigin(raw, r.Host) {
			return "refused cross-origin mutation"
		}
	}
	return ""
}

const serveCapabilityHeader = "X-Tusker-Capability"

func (s *serveServer) mutationRefusal(r *http.Request) string {
	if reason := serveMutationOriginRefusal(r); reason != "" {
		return reason
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		return "refused mutation method"
	}
	if s.requireCapability {
		contentType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]))
		if contentType != "application/json" {
			return "refused mutation content type"
		}
		if s.mutationToken == "" || !secureTokenEqual(r.Header.Get(serveCapabilityHeader), s.mutationToken) {
			return "refused mutation without serve capability"
		}
	}
	return ""
}

func secureTokenEqual(got, want string) bool {
	if strings.TrimSpace(got) == "" || want == "" || len(got) != len(want) {
		return false
	}
	var diff byte
	for i := range want {
		diff |= got[i] ^ want[i]
	}
	return diff == 0
}

func serveRequestHostIsLoopback(hostport string) bool {
	host := strings.TrimSpace(hostport)
	if host == "" {
		return false
	}
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	return serveIsLoopbackHost(host)
}

func serveSameOrigin(rawOrigin, requestHost string) bool {
	u, err := url.Parse(rawOrigin)
	if err != nil || u == nil || strings.TrimSpace(u.Host) == "" {
		return false
	}
	return serveCanonicalOriginHost(u.Host, u.Scheme) == serveCanonicalOriginHost(requestHost, "http")
}

func serveCanonicalOriginHost(hostport, scheme string) string {
	host := strings.TrimSpace(hostport)
	port := ""
	normalizedScheme := strings.ToLower(strings.TrimSpace(scheme))
	if normalizedScheme == "" {
		normalizedScheme = "http"
	}
	if parsedHost, parsedPort, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
		port = parsedPort
	}
	host = strings.ToLower(strings.Trim(host, "[] "))
	if port == "" {
		switch normalizedScheme {
		case "https":
			port = "443"
		default:
			port = "80"
		}
	}
	return normalizedScheme + "://" + net.JoinHostPort(host, port)
}

func parseTruthyQuery(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "t", "yes", "y", "on", "all":
		return true
	default:
		return false
	}
}

func (s *serveServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	tracked := &serveResponseWriter{ResponseWriter: w}
	w = tracked
	serveSecurityHeaders(w)
	// Long-lived SSE connections must not consume the admission budget reserved
	// for health, reads, and control mutations. Otherwise enough idle streams can
	// make the entire local control plane return 503 indefinitely.
	admission := s.requestAdmission
	if strings.TrimSuffix(r.URL.Path, "/") == "/api/stream" {
		admission = s.streamAdmission
	}
	if admission != nil {
		select {
		case admission <- struct{}{}:
			defer func() { <-admission }()
		default:
			serveJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "serve admission limit reached"})
			return
		}
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("tusker serve recovered handler panic: path=%s panic=%v", r.URL.Path, recovered)
			if !responseCommitted(w) {
				serveJSON(w, http.StatusInternalServerError, map[string]any{"error": "internal server error"})
			}
		}
	}()
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
		s.handleAPI(w, r)
		return
	}
	s.handleAssets(w, r)
}

type serveResponseWriter struct {
	http.ResponseWriter
	committed bool
}

func (w *serveResponseWriter) WriteHeader(status int) {
	w.committed = true
	w.ResponseWriter.WriteHeader(status)
}
func (w *serveResponseWriter) Write(p []byte) (int, error) {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}
func (w *serveResponseWriter) Committed() bool { return w.committed }
func (w *serveResponseWriter) Flush() {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func serveSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
}

type responseCommitTracker interface{ Committed() bool }

func responseCommitted(w http.ResponseWriter) bool {
	if tracker, ok := w.(responseCommitTracker); ok {
		return tracker.Committed()
	}
	return false
}

func (s *serveServer) handleAPI(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == "" {
		path = "/"
	}
	if r.Method == http.MethodGet && path == "/api/capability" {
		w.Header().Set("Cache-Control", "no-store")
		serveJSON(w, http.StatusOK, map[string]string{"capability": s.mutationToken, "operatorActor": s.operatorActor})
		return
	}
	if path == "/api/capabilities" {
		s.handleCapabilities(w, r)
		return
	}
	if r.Method == http.MethodPost {
		if reason := s.mutationRefusal(r); reason != "" {
			serveJSON(w, http.StatusForbidden, serveActionResult{OK: false, Refused: true, Reason: reason})
			return
		}
		if path == "/api/run-artifacts/purge" {
			report, err := purgeRunArtifacts(s.store, time.Now().UTC(), true)
			if err != nil {
				serveJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
				return
			}
			serveJSON(w, http.StatusOK, report)
			return
		}
		if path == "/api/worker/lifecycle" {
			s.handleWorkerLifecycle(w, r)
			return
		}
		if projectID, ok := serveProjectRefreshID(path); ok {
			s.handleProjectRefresh(w, projectID)
			return
		}
		if taskID, ok := serveRunInterruptTaskID(path); ok {
			s.handleRunInterrupt(w, r, taskID)
			return
		}
		if executionID, ok := serveExecutionCancelID(path); ok {
			s.handleExecutionCancel(w, r, executionID)
			return
		}
		if executionID, ok := serveExecutionActionID(path, "rename"); ok {
			s.handleExecutionRename(w, r, executionID)
			return
		}
		if executionID, ok := serveExecutionActionID(path, "bind"); ok {
			s.handleExecutionBind(w, r, executionID)
			return
		}
	}
	if r.Method == http.MethodPut && path == "/api/docgraph/doc" {
		if reason := s.mutationRefusal(r); reason != "" {
			serveJSON(w, http.StatusForbidden, serveActionResult{OK: false, Refused: true, Reason: reason})
			return
		}
		s.handleDocgraphDocSave(w, r)
		return
	}
	if s.handleTaskAuthoringMutation(w, r, path) || s.handleAPIMutation(w, r, path) {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		serveJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "unsupported API method"})
		return
	}
	switch {
	case path == "/api/stream":
		s.handleStream(w, r)
	case path == "/api/daemon":
		s.handleDaemon(w, r)
	case path == "/api/projects":
		s.handleProjects(w, r)
	case strings.HasPrefix(path, "/api/projects/"):
		if parts := strings.Split(strings.Trim(path, "/"), "/"); len(parts) == 4 && parts[1] == "projects" && parts[3] == "automation-scope" {
			s.handleProjectAutomationScope(w, parts[2])
			return
		}
		if projectID, ok := serveProjectIconID(path); ok {
			s.handleProjectIcon(w, r, projectID)
			return
		}
		if parts := strings.Split(strings.Trim(path, "/"), "/"); len(parts) == 6 && parts[3] == "waves" && parts[5] == "review" {
			s.handleWaveReviewAPI(w, parts[2], parts[4])
			return
		}
		serveJSON(w, http.StatusNotFound, map[string]any{"error": "project endpoint not found"})
	case path == "/api/config":
		s.handleConfig(w, r)
	case path == "/api/needs":
		s.handleNeeds(w, r)
	case path == "/api/approvals":
		s.handleAgentAccessApprovals(w, r)
	case strings.HasPrefix(path, "/api/approvals/"):
		s.handleAgentAccessApproval(w, r, strings.TrimPrefix(path, "/api/approvals/"))
	case path == "/api/digest":
		s.handleDigest(w, r)
	case path == "/api/summary":
		s.handleSummary(w, r)
	case path == "/api/morning-brief":
		s.handleScheduledPromotionMorningBrief(w, r)
	case path == "/api/factory-operations":
		s.handleFactoryOperations(w, r)
	case path == "/api/runs":
		s.handleRuns(w, r)
	case path == "/api/runner/conformance":
		s.handleRunnerConformance(w, r, nil)
	case path == "/api/models":
		s.handleModelLevels(w, r, nil)
	case path == "/api/models/catalog":
		s.handleModelCatalog(w, r)
	case path == "/api/executions":
		s.handleExecutionGraph(w, r)
	case path == "/api/processes":
		s.handleProcesses(w, r)
	case path == "/api/executions/inbox":
		s.handleExecutionInbox(w, r)
	case path == "/api/executions/timeline":
		s.handleExecutionTimeline(w, r)
	case strings.HasPrefix(path, "/api/executions/"):
		if executionID, ok := serveExecutionActionID(path, "binding-preview"); ok {
			s.handleExecutionBindPreview(w, r, executionID)
			return
		}
		serveJSON(w, http.StatusNotFound, map[string]any{"error": "execution endpoint not found"})
	case strings.HasPrefix(path, "/api/runs/"):
		s.handleRun(w, r, strings.TrimPrefix(path, "/api/runs/"))
	case path == "/api/now":
		s.handleNow(w, r)
	case strings.HasPrefix(path, "/api/now/"):
		s.handleNowUnit(w, r, strings.TrimPrefix(path, "/api/now/"))
	case path == "/api/epics":
		s.handleEpics(w, r)
	case path == "/api/waves":
		s.handleWaves(w, r)
	case strings.HasPrefix(path, "/api/waves/"):
		s.handleWave(w, r, strings.TrimPrefix(path, "/api/waves/"))
	case path == "/api/gates":
		s.handleGates(w, r)
	case strings.HasPrefix(path, "/api/gates/"):
		s.handleGate(w, r, strings.TrimPrefix(path, "/api/gates/"))
	case path == "/api/evidence":
		s.handleEvidence(w, r)
	case strings.HasPrefix(path, "/api/evidence/"):
		s.handleEvidenceDoc(w, r, strings.TrimPrefix(path, "/api/evidence/"))
	case path == "/api/decisions":
		s.handleDecisions(w, r)
	case strings.HasPrefix(path, "/api/decisions/"):
		s.handleDecision(w, r, strings.TrimPrefix(path, "/api/decisions/"))
	case path == "/api/feedback":
		s.handleFeedback(w, r)
	case strings.HasPrefix(path, "/api/feedback/"):
		s.handleFeedbackDoc(w, r, strings.TrimPrefix(path, "/api/feedback/"))
	case path == "/api/attempts":
		s.handleAttempts(w, r)
	case strings.HasPrefix(path, "/api/attempts/"):
		s.handleAttempt(w, r, strings.TrimPrefix(path, "/api/attempts/"))
	case strings.HasPrefix(path, "/api/work-measurement/"):
		s.handleWorkMeasurement(w, r, strings.TrimPrefix(path, "/api/work-measurement/"))
	case path == "/api/tasks":
		s.handleTasks(w, r)
	case path == "/api/archived":
		s.handleArchived(w, r)
	case path == "/api/messages":
		s.handleAgentMessages(w, r)
	case strings.HasPrefix(path, "/api/messages/"):
		s.handleAgentMessage(w, r, strings.TrimPrefix(path, "/api/messages/"))
	case strings.HasPrefix(path, "/api/tasks/"):
		s.handleTask(w, r, strings.TrimPrefix(path, "/api/tasks/"))
	case path == "/api/docs":
		s.handleDocs(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/docs/"):
		s.handleDoc(w, r, strings.TrimPrefix(r.URL.Path, "/api/docs/"))
	case path == "/api/docgraph":
		s.handleDocgraph(w, r)
	case path == "/api/docgraph/doc":
		s.handleDocgraphDoc(w, r)
	case path == "/api/roster":
		s.handleRoster(w, r)
	case path == "/api/review/batch":
		s.handleReviewBatch(w, r)
	default:
		serveJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
	}
}

func (s *serveServer) handleConfig(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		serveJSON(w, http.StatusBadRequest, map[string]any{"error": "config key is required"})
		return
	}
	project, err := s.projectForSnapshot(strings.TrimSpace(r.URL.Query().Get("project")))
	if err != nil {
		serveJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	report, err := configResolveForPaths(project.RepoRoot, project.VaultRoot, true, key)
	if err != nil {
		serveJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	serveJSON(w, http.StatusOK, map[string]any{
		"ok": true, "key": report.Key, "value": report.Value, "source": report.Source,
		"path": report.Path, "sources": report.Sources, "resolution": report,
	})
}

func (s *serveServer) handleReviewBatch(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	serveJSON(w, http.StatusOK, serveReviewBatchFor(snap))
}

// serveReviewBatchFor keeps the wave boundary authoritative on the server.
// Only open waves participate. A task may be shown in a batch when it is
// reviewable (or already accepted), while readiness requires a real review
// member and every canonical member to satisfy the review boundary.
func serveReviewBatchFor(snap serveSnapshot, contexts ...*waveMaterialReadContext) serveReviewBatch {
	idx := serveSnapshotV7Index(snap)
	context := sharedWaveMaterialReadContext(contexts)
	byWave := make(map[string][]serveTaskCapsule)
	unwaved := make([]serveTaskCapsule, 0)
	knownWaves := make(map[string]bool, len(snap.waves))
	eligibleWaves := make(map[string]bool, len(snap.waves))
	waveForTask := make(map[string]string)
	for _, wave := range snap.waves {
		waveID := stringField(wave.Data, "id")
		if waveID == "" {
			continue
		}
		knownWaves[waveID] = true
		for _, taskID := range normalizeList(wave.Data["members"]) {
			// The wave member list is the locked batch boundary. A task's
			// mutable wave field cannot add it to a review batch.
			if _, exists := waveForTask[taskID]; !exists {
				waveForTask[taskID] = waveID
			}
		}
		if !serveReviewWaveCandidate(wave) {
			continue
		}
		eligibleWaves[waveID] = true
	}
	for _, task := range snap.tasks {
		if !serveReviewBatchCandidate(snap, task) {
			continue
		}
		capsule := serveTaskCapsuleFor(snap, task)
		taskID := stringField(task.Data, "id")
		waveID := waveForTask[taskID]
		if waveID == "" {
			// A known wave's member list is authoritative. The task field is
			// only a fallback for legacy/unwaved records, never a way to add a
			// task to an existing batch boundary.
			taskWaveID := strings.TrimSpace(stringField(task.Data, "wave"))
			if knownWaves[taskWaveID] {
				if !eligibleWaves[taskWaveID] {
					continue
				}
			} else {
				waveID = taskWaveID
			}
		}
		if waveID != "" && knownWaves[waveID] && !eligibleWaves[waveID] {
			continue
		}
		if waveID == "" || !knownWaves[waveID] {
			unwaved = append(unwaved, capsule)
			continue
		}
		byWave[waveID] = append(byWave[waveID], capsule)
	}

	waves := make([]serveReviewWave, 0, len(byWave))
	for _, wave := range snap.waves {
		waveID := stringField(wave.Data, "id")
		if !eligibleWaves[waveID] {
			continue
		}
		members := byWave[waveID]
		if len(members) == 0 {
			continue
		}
		sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
		waves = append(waves, serveReviewWave{
			WaveID: waveID, Title: firstNonEmpty(stringField(wave.Data, "title"), waveID),
			Authorization:  serveCachedWaveAuthorization(snap, idx, wave, context),
			ReadyForReview: serveWaveReadyForReview(snap, wave), Members: members,
		})
	}
	sort.Slice(waves, func(i, j int) bool { return waves[i].WaveID < waves[j].WaveID })
	sort.Slice(unwaved, func(i, j int) bool { return unwaved[i].ID < unwaved[j].ID })
	return serveReviewBatch{Waves: waves, Unwaved: unwaved}
}

func serveReviewBatchCandidate(snap serveSnapshot, task Note) bool {
	status := strings.ToLower(strings.TrimSpace(stringField(task.Data, "status")))
	if status == "cancelled" || status == "superseded" {
		return false
	}
	if status == "review" || status == "done" {
		return true
	}
	// Human-owned gates are still useful in the flat review queue, even when
	// their durable task status remains backlog. They never make a wave ready
	// without a durable status=review member.
	return serveTaskStatus(snap, task) == "review" && serveHumanActionForTask(snap, task) != nil
}

func serveReviewWaveCandidate(wave Note) bool {
	if v7WaveHasDurableTerminal(wave) {
		return false
	}
	return true
}

func serveWaveReadyForReview(snap serveSnapshot, wave Note) bool {
	tasks := snap.notesByID
	if tasks == nil {
		tasks = make(map[string]Note, len(snap.tasks))
		for _, candidate := range snap.tasks {
			tasks[stringField(candidate.Data, "id")] = candidate
		}
	}
	hasReview := false
	for _, taskID := range normalizeList(wave.Data["members"]) {
		task, ok := tasks[taskID]
		if !ok || serveNoteKind(task) != "task" {
			return false
		}
		status := strings.ToLower(strings.TrimSpace(stringField(task.Data, "status")))
		if status == "cancelled" || status == "superseded" {
			// Discarded members are historical tombstones, not required
			// review work. They remain outside the candidate projection.
			continue
		}
		for _, run := range snap.runs {
			if (run.ItemID == taskID || run.RecordID == taskID) && isDispatchingLeaseState(run.LeaseState) {
				return false
			}
		}
		if status == "review" {
			hasReview = true
			continue
		}
		if status != "done" {
			return false
		}
	}
	return hasReview
}

func serveSnapshotV7Index(snap serveSnapshot) v7Index {
	idx := v7Index{Tasks: map[string]Note{}, Gates: map[string]Note{}, Waves: map[string]Note{}, Evidence: map[string][]Note{}, Attempts: map[string][]Note{}, archive: newV7ArchiveLookup(snap.project.VaultRoot)}
	for _, task := range snap.tasks {
		idx.Tasks[stringField(task.Data, "id")] = task
	}
	for _, gate := range snap.gates {
		idx.Gates[stringField(gate.Data, "id")] = gate
	}
	for _, wave := range snap.waves {
		idx.Waves[stringField(wave.Data, "id")] = wave
	}
	for _, evidence := range snap.evidence {
		idx.Evidence[stringField(evidence.Data, "task")] = append(idx.Evidence[stringField(evidence.Data, "task")], evidence)
	}
	for _, attempt := range snap.attemptNotes {
		idx.Attempts[stringField(attempt.Data, "task")] = append(idx.Attempts[stringField(attempt.Data, "task")], attempt)
	}
	return idx
}

func (s *serveServer) handleScheduledPromotionMorningBrief(w http.ResponseWriter, r *http.Request) {
	now := s.now()
	night, err := scheduledPromotionMorningBriefNight(r.URL.Query().Get("date"), now)
	if err != nil {
		serveJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	vaultPath := firstNonEmpty(strings.TrimSpace(snap.project.VaultRoot), s.vaultPath)
	brief, err := buildScheduledPromotionMorningBrief(vaultPath, snap.projectID, snap.workflow, s.store, night, now)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	serveJSON(w, http.StatusOK, brief)
}

func (s *serveServer) handleFactoryOperations(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	vaultPath := firstNonEmpty(strings.TrimSpace(snap.project.VaultRoot), s.vaultPath)
	projection, err := buildFactoryOperationsWithIndex(vaultPath, snap.project, snap.workflow, s.store, s.now(), serveSnapshotIndex(snap), newWaveMaterialReadContext())
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	serveJSON(w, http.StatusOK, projection)
}

func serveRunInterruptTaskID(path string) (string, bool) {
	const prefix = "/api/runs/"
	const suffix = "/interrupt"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return "", false
	}
	taskID := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	if taskID == "" || strings.Contains(taskID, "/") {
		return "", false
	}
	return taskID, true
}

func (s *serveServer) handleAssets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "read-only", http.StatusMethodNotAllowed)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	if serveFSExists(s.assets, path) {
		serveStaticFile(w, r, s.assets, path)
		return
	}
	// A missing build asset is a stale chunk from an older build. Answering with
	// the SPA document makes the browser parse HTML as a module, which fails
	// without the preload error the UI reloads on.
	if strings.HasPrefix(path, "assets/") {
		http.NotFound(w, r)
		return
	}
	serveStaticFile(w, r, s.assets, "index.html")
}

func serveStaticFile(w http.ResponseWriter, r *http.Request, assets fs.FS, path string) {
	file, err := assets.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	if ctype := mime.TypeByExtension(filepath.Ext(path)); ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}
	w.Header().Set("Cache-Control", serveStaticCacheControl(path))
	http.ServeContent(w, r, path, info.ModTime(), file.(io.ReadSeeker))
}

func serveStaticCacheControl(path string) string {
	clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(path)), "/")
	if strings.HasPrefix(clean, "assets/") && serveAssetIsFingerprinted(clean) {
		return "public, max-age=31536000, immutable"
	}
	// The SPA document may be stored so the native app can render it while the
	// daemon starts, but a live server must revalidate it before normal reuse.
	return "no-cache"
}

func serveAssetIsFingerprinted(path string) bool {
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	dash := strings.LastIndex(stem, "-")
	if dash < 0 || len(stem[dash+1:]) < 8 {
		return false
	}
	for _, char := range stem[dash+1:] {
		if (char < 'a' || char > 'z') &&
			(char < 'A' || char > 'Z') &&
			(char < '0' || char > '9') &&
			char != '_' && char != '-' {
			return false
		}
	}
	return true
}

func serveFSExists(files fs.FS, path string) bool {
	info, err := fs.Stat(files, path)
	return err == nil && !info.IsDir()
}

func serveJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// loadSnapshot retains the launch project's compatibility path for callers
// without a project selector. All HTTP reads use loadSnapshotForProject.
func (s *serveServer) loadSnapshot() (serveSnapshot, error) {
	return s.loadSnapshotForProject("")
}

func (s *serveServer) projectForSnapshot(projectID string) (RegisteredProject, error) {
	projectID = strings.TrimSpace(projectID)
	loaded, err := loadRegisteredProjects(s.store, registeredProjectLoadOptions{MetadataOnly: true, LoadDisabled: true})
	if err == nil {
		for _, item := range loaded {
			project := item.Project
			if projectID != "" && project.ProjectID == projectID {
				return project, nil
			}
			if projectID == "" && (sameCanonicalProjectPath(project.VaultRoot, s.vaultPath) || sameCanonicalProjectPath(project.RepoRoot, s.repoRoot)) {
				return project, nil
			}
		}
	}
	if projectID != "" {
		return RegisteredProject{}, tuskerError(errorNotFound, "registered project not found: "+projectID)
	}
	resolvedID, resolveErr := resolveV7ProjectID(s.vaultPath)
	if resolveErr != nil {
		resolvedID = sanitizeProjectID(filepath.Base(s.repoRoot))
	}
	return RegisteredProject{
		ProjectID: resolvedID, ProjectKey: projectKeyFromPath(s.repoRoot), Name: filepath.Base(s.repoRoot),
		RepoRoot: s.repoRoot, VaultRoot: s.vaultPath, WorkflowPath: workflowPath(s.vaultPath), Enabled: true, Health: projectHealthHealthy,
	}, nil
}

func serveSnapshotKey(project RegisteredProject) string {
	return firstNonEmpty(project.ProjectID, filepath.Clean(project.VaultRoot), filepath.Clean(project.RepoRoot))
}

func (s *serveServer) cachedProjectForSnapshot(projectID string) (RegisteredProject, bool) {
	projectID = strings.TrimSpace(projectID)
	s.snapshotMu.Lock()
	defer s.snapshotMu.Unlock()
	if entry := s.snapshots[projectID]; projectID != "" && entry != nil && !entry.invalid {
		return entry.project, true
	}
	for _, entry := range s.snapshots {
		if entry == nil || entry.invalid {
			continue
		}
		if projectID != "" && entry.project.ProjectID == projectID {
			return entry.project, true
		}
		if projectID == "" && (sameCanonicalProjectPath(entry.project.VaultRoot, s.vaultPath) || sameCanonicalProjectPath(entry.project.RepoRoot, s.repoRoot)) {
			return entry.project, true
		}
	}
	return RegisteredProject{}, false
}

func (s *serveServer) loadSnapshotForRequest(r *http.Request) (serveSnapshot, error) {
	projectID := strings.TrimSpace(r.URL.Query().Get("project"))
	noteServeProjectInteraction(projectID, time.Now())
	return s.loadSnapshotForProject(projectID)
}

const (
	serveInteractionCause = "serve_interaction"
	// serveInteractionDebounce turns a burst of UI requests for one project
	// (opening it, clicking around, refetches) into one daemon rescan.
	serveInteractionDebounce = time.Minute
)

var serveInteractions = struct {
	sync.Mutex
	last map[string]time.Time
}{last: map[string]time.Time{}}

// noteServeProjectInteraction tells the daemon the operator is using a
// project, at most once per serveInteractionDebounce. Only a request naming
// the project counts; listing projects in the sidebar does not.
func noteServeProjectInteraction(projectID string, now time.Time) {
	if projectID == "" {
		return
	}
	serveInteractions.Lock()
	last, seen := serveInteractions.last[projectID]
	fire := !seen || now.Sub(last) >= serveInteractionDebounce
	if fire {
		serveInteractions.last[projectID] = now
	}
	serveInteractions.Unlock()
	if fire {
		_ = daemonControlOneWaySender(DefaultStateRoot(), daemonControlRequest{Command: "reconcile_project", ProjectID: projectID, Cause: serveInteractionCause}, 250*time.Millisecond)
	}
}

func (s *serveServer) loadSnapshotForProject(projectID string) (serveSnapshot, error) {
	return s.loadSnapshotForProjectMode(projectID, false)
}

func (s *serveServer) loadFreshSnapshotForProject(projectID string) (serveSnapshot, error) {
	return s.loadSnapshotForProjectMode(projectID, true)
}

func (s *serveServer) loadSnapshotForProjectMode(projectID string, waitFresh bool) (serveSnapshot, error) {
	project, cached := s.cachedProjectForSnapshot(projectID)
	if !cached {
		var err error
		project, err = s.projectForSnapshot(projectID)
		if err != nil {
			return serveSnapshot{}, err
		}
	}
	key := serveSnapshotKey(project)
	for {
		s.snapshotMu.Lock()
		if s.snapshots == nil {
			s.snapshots = map[string]*serveSnapshotEntry{}
		}
		entry := s.snapshots[key]
		if entry == nil {
			entry = &serveSnapshotEntry{project: project}
			s.snapshots[key] = entry
		} else {
			entry.project = project
		}
		if entry.ready && !entry.building && !entry.invalid && !entry.runtimeInvalid {
			snap, cachedErr := entry.snapshot, entry.err
			s.snapshotMu.Unlock()
			return snap, cachedErr
		}
		if entry.building {
			if entry.ready && !waitFresh {
				snap, cachedErr := entry.snapshot, entry.err
				s.snapshotMu.Unlock()
				return snap, cachedErr
			}
			done := entry.done
			s.snapshotMu.Unlock()
			<-done
			// Removal/rebind may have discarded the entry while this request
			// waited. Resolve its registration again before reusing old roots.
			s.snapshotMu.Lock()
			discarded := s.snapshots[key] != entry || entry.invalid
			s.snapshotMu.Unlock()
			if discarded {
				var err error
				project, err = s.projectForSnapshot(projectID)
				if err != nil {
					return serveSnapshot{}, err
				}
				key = serveSnapshotKey(project)
			}
			continue
		}
		runtimeOnly := entry.ready && !entry.invalid && entry.runtimeInvalid
		previousSnapshot := entry.snapshot
		metadataHash := entry.metadataHash
		entry.building = true
		// Consume the invalidation that selected this build. A later invalidation
		// remains visible until after the build and forces a retry below.
		entry.invalid = false
		entry.runtimeInvalid = false
		entry.done = make(chan struct{})
		wasReady := entry.ready
		s.snapshotMu.Unlock()

		var snap serveSnapshot
		var buildErr error
		if runtimeOnly {
			snap, buildErr = s.refreshSnapshotRuntime(previousSnapshot)
		} else {
			snap, buildErr = s.buildSnapshotForProject(project, false)
			if buildErr == nil {
				// The wave views resolve spec links through the docs corpus; parse
				// it now, off the request path, so the Waves tab opens warm.
				go func(repoRoot string) { _, _ = docgraph.CachedResolver(repoRoot) }(v7RepoRoot(project.VaultRoot))
			}
		}
		contentHash := ""
		if buildErr == nil {
			if !runtimeOnly {
				metadataHash = serveSnapshotMetadataContentHash(snap)
			}
			contentHash = metadataHash + ":" + serveSnapshotRuntimeContentHash(snap)
		}
		s.snapshotMu.Lock()
		if entry.invalid || entry.runtimeInvalid {
			if !entry.invalid {
				// A runtime event must not replace a discarded full rebuild
				// with the previous metadata snapshot on the retry.
				if !runtimeOnly {
					entry.invalid = true
				}
				entry.building = false
				close(entry.done)
				s.snapshotMu.Unlock()
				continue
			}
			// A mutation (notably project rebind) invalidated this build while it
			// was reading the old roots. Never publish or return that stale
			// projection; wake waiters, discard this entry, and reload the
			// registered project before rebuilding.
			entry.building = false
			close(entry.done)
			current := s.snapshots[key]
			if current == entry {
				delete(s.snapshots, key)
			}
			s.snapshotMu.Unlock()
			if current != entry {
				disposeCachedNotes(project.VaultRoot)
			}
			freshProject, freshErr := s.projectForSnapshot(projectID)
			if freshErr != nil {
				return serveSnapshot{}, freshErr
			}
			project = freshProject
			key = serveSnapshotKey(project)
			continue
		}
		previousHash := entry.contentHash
		entry.snapshot = snap
		entry.contentHash = contentHash
		entry.metadataHash = metadataHash
		entry.err = buildErr
		entry.ready = buildErr == nil
		entry.invalid = false
		entry.building = false
		entry.builtAt = s.now()
		if runtimeOnly {
			entry.runtimeBuildCount++
		} else {
			entry.buildCount++
		}
		close(entry.done)
		s.snapshotMu.Unlock()
		if wasReady && buildErr == nil && contentHash != previousHash {
			if runtimeOnly {
				s.broadcastProjectRuntimeSnapshotRefresh(snap.projectID)
			} else {
				s.broadcastProjectSnapshotRefresh(snap.projectID)
			}
		}
		return snap, buildErr
	}
}

func (s *serveServer) warmSnapshot(projectID string) {
	_, _ = s.loadFreshSnapshotForProject(projectID)
}

func (s *serveServer) refreshProjectSnapshot(projectID string) {
	s.invalidateProjectSnapshot(projectID)
	s.broadcastProjectSnapshotRefresh(projectID)
}

func (s *serveServer) broadcastProjectSnapshotRefresh(projectID string) {
	if s.stream != nil {
		s.stream.Broadcast(serveStreamEvent{
			Kind: "projection_refreshed", Project: strings.TrimSpace(projectID),
			Keys: []string{"projects", "needs", "runs", "tasks", "epics", "docs", "waves", "gates", "evidence", "decisions", "feedback", "attempts", "review:batch", "factory-operations"},
		})
	}
}

func (s *serveServer) buildSnapshotForProject(project RegisteredProject, includeQueue bool) (serveSnapshot, error) {
	started := time.Now()
	projectLabel := firstNonEmpty(strings.TrimSpace(project.ProjectID), strings.TrimSpace(project.ProjectKey), filepath.Base(project.RepoRoot))
	contentsStarted := time.Now()
	loaded, err := loadProjectContents(s.store, project, true)
	if err != nil {
		serveSnapshotLogf("serve snapshot build: project=%s phase=load_contents duration=%s error=%v", projectLabel, time.Since(contentsStarted), err)
		return serveSnapshot{}, err
	}
	contentsDuration := time.Since(contentsStarted)
	project = loaded.Project
	notes := loaded.Notes
	projectID, err := resolveV7ProjectID(project.VaultRoot)
	if err != nil {
		projectID = firstNonEmpty(project.ProjectID, sanitizeProjectID(filepath.Base(project.RepoRoot)))
	}
	snap := serveSnapshot{
		projectID:         projectID,
		derived:           newServeSnapshotDerived(),
		projectName:       firstNonEmpty(project.Name, filepath.Base(project.RepoRoot)),
		project:           project,
		projectRegistered: project.ProjectID != "",
		notesByID:         map[string]Note{},
		queue:             map[string]automationTaskExplanation{},
	}
	snap.workflow = loaded.Workflow.Data
	snap.workflowFile = loaded.Workflow
	for _, note := range notes {
		id := stringField(note.Data, "id")
		if id != "" {
			snap.notesByID[id] = note
		}
		switch serveNoteKind(note) {
		case "task":
			snap.tasks = append(snap.tasks, note)
		case "epic":
			snap.epics = append(snap.epics, note)
		case "gate":
			snap.gates = append(snap.gates, note)
		case "wave":
			snap.waves = append(snap.waves, note)
		case "evidence":
			snap.evidence = append(snap.evidence, note)
		case "decision":
			snap.decisions = append(snap.decisions, note)
		case "attempt":
			snap.attemptNotes = append(snap.attemptNotes, note)
		case "escalation":
			snap.escalations = append(snap.escalations, note)
			if strings.EqualFold(stringField(note.Data, "status"), escalationStatusOpen) && strings.EqualFold(stringField(note.Data, "severity"), "P0") {
				snap.openP0Escalation = true
			}
		}
	}
	snap.projectID = firstNonEmpty(project.ProjectID, snap.projectID)
	if snap.project.ProjectID == "" {
		snap.project = RegisteredProject{
			ProjectID:    snap.projectID,
			ProjectKey:   projectKeyFromPath(project.RepoRoot),
			Name:         snap.projectName,
			RepoRoot:     project.RepoRoot,
			VaultRoot:    project.VaultRoot,
			WorkflowPath: workflowPath(project.VaultRoot),
			Enabled:      true,
			Health:       projectHealthHealthy,
		}
	}
	runsStarted := time.Now()
	runs, truncated, err := s.store.ListRunsForProjectPage(snap.projectID, serveSnapshotRunCap)
	if err != nil {
		serveSnapshotLogf("serve snapshot build: project=%s phase=list_runs duration=%s error=%v", projectLabel, time.Since(runsStarted), err)
		return serveSnapshot{}, err
	} else if truncated {
		serveSnapshotLogf("serve snapshot build: project=%s phase=list_runs duration=%s error=run_cap_exceeded", projectLabel, time.Since(runsStarted))
		return serveSnapshot{}, tuskerError(
			"RUNTIME_RUN_SNAPSHOT_LIMIT",
			fmt.Sprintf("project %s exceeds the Serve runtime snapshot limit of %d runs", snap.projectID, serveSnapshotRunCap),
			withHint("archive or remove retired runtime rows before using Serve; partial runtime state is never presented as authoritative"),
		)
	} else {
		snap.runs = runs
	}
	runsDuration := time.Since(runsStarted)
	queueDuration := time.Duration(0)
	if includeQueue {
		queueStarted := time.Now()
		snap.queue = s.loadQueueExplanationsForProject(project)
		queueDuration = time.Since(queueStarted)
	}
	docsStarted := time.Now()
	snap.docs, err = serveDocList(project.RepoRoot, project.VaultRoot, snap.workflow.Runtime.Serve.DocsDirs)
	if err != nil {
		serveSnapshotLogf("serve snapshot build: project=%s phase=load_docs duration=%s error=%v", projectLabel, time.Since(docsStarted), err)
		return serveSnapshot{}, err
	}
	docsDuration := time.Since(docsStarted)
	snap.openQuestions, err = s.serveOpenQuestions(snap)
	if err != nil {
		return serveSnapshot{}, err
	}
	snap.permissionWaits, err = s.servePermissionWaits(snap)
	if err != nil {
		return serveSnapshot{}, err
	}
	snap.needs = serveNeeds(snap, s.now())
	serveSnapshotLogf(
		"serve snapshot build: project=%s total=%s contents=%s runs=%s queue=%s docs=%s notes=%d tasks=%d runs_count=%d queue_count=%d needs=%d",
		projectLabel, time.Since(started), contentsDuration, runsDuration, queueDuration, docsDuration,
		len(notes), len(snap.tasks), len(snap.runs), len(snap.queue), len(snap.needs),
	)
	return snap, nil
}

func (s *serveServer) invalidateProjectSnapshot(projectID string) {
	projectID = strings.TrimSpace(projectID)
	s.snapshotMu.Lock()
	for key, entry := range s.snapshots {
		if entry == nil {
			continue
		}
		if projectID == "" || entry.project.ProjectID == projectID || key == projectID {
			entry.invalid = true
		}
	}
	s.snapshotMu.Unlock()
	s.summaryMu.Lock()
	s.summary = nil
	s.summaryAt = time.Time{}
	s.summaryMu.Unlock()
}

func (s *serveServer) cachedNeedsCount(projectID string) (int, bool) {
	projectID = strings.TrimSpace(projectID)
	s.snapshotMu.Lock()
	defer s.snapshotMu.Unlock()
	for _, entry := range s.snapshots {
		if entry == nil || !entry.ready || entry.err != nil || entry.invalid || entry.runtimeInvalid {
			continue
		}
		if projectID == entry.project.ProjectID || projectID == entry.snapshot.projectID {
			return nowNeedsLiveCount(snapshotNeedsYou(entry.snapshot, s.now())), true
		}
	}
	return 0, false
}

func (s *serveServer) cachedSnapshotForProject(projectID string) (serveSnapshot, bool) {
	projectID = strings.TrimSpace(projectID)
	s.snapshotMu.Lock()
	defer s.snapshotMu.Unlock()
	for _, entry := range s.snapshots {
		if entry == nil || !entry.ready || entry.err != nil || entry.invalid || entry.runtimeInvalid {
			continue
		}
		if projectID == entry.project.ProjectID || projectID == entry.snapshot.projectID {
			return entry.snapshot, true
		}
	}
	return serveSnapshot{}, false
}

func (s *serveServer) loadQueueExplanationsForProject(project RegisteredProject) map[string]automationTaskExplanation {
	return s.loadQueueExplanationsForProjectMode(project, false)
}

func (s *serveServer) loadQueueExplanationsForProjectMode(project RegisteredProject, checkRunnerHealth bool) map[string]automationTaskExplanation {
	ctx, err := loadAutomationCommandContextWithStore(Args{"vault": project.VaultRoot, "repo": project.RepoRoot}, DefaultStateRoot(), s.store)
	if err != nil {
		return map[string]automationTaskExplanation{}
	}
	defer ctx.Close()
	// Serve is a read-only control surface. Runner preflight belongs at the
	// explicit claim boundary, not on dashboard reads.
	report := ctx.automationQueueReportWithRunnerHealth(checkRunnerHealth)
	out := map[string]automationTaskExplanation{}
	for _, explanation := range append(report.Eligible, report.Blocked...) {
		out[explanation.ID] = explanation
	}
	return out
}

func sameCleanPath(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	l, _ := filepath.Abs(left)
	r, _ := filepath.Abs(right)
	return filepath.Clean(l) == filepath.Clean(r)
}

func serveNoteKind(note Note) string {
	return strings.ToLower(firstNonEmpty(stringField(note.Data, "kind"), stringField(note.Data, "type")))
}

func (s *serveServer) handleDaemon(w http.ResponseWriter, _ *http.Request) {
	snap, err := s.loadSnapshot()
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	serveJSON(w, http.StatusOK, s.daemonStatusFromSnapshot(snap))
}

func (s *serveServer) daemonStatusFromSnapshot(snap serveSnapshot) *serveDaemonStatus {
	active := 0
	parked := 0
	for _, run := range snap.runs {
		if !run.Terminal && isDispatchingLeaseState(run.LeaseState) {
			active++
		}
		if LeaseState(strings.TrimSpace(run.LeaseState)) == LeaseStateParkedNoProgress {
			parked++
		}
	}
	queued := 0
	for _, explanation := range snap.queue {
		if explanation.Dispatchable {
			queued++
		}
	}
	daemonStatus, _ := s.store.DaemonStatus()
	loadedProjects, _ := loadRegisteredProjects(s.store, registeredProjectLoadOptions{MetadataOnly: true, LoadDisabled: true})
	projects := loadedRegisteredProjects(loadedProjects)
	limit, _ := s.store.GlobalActiveRunLimit()
	if limit <= 0 {
		limit = 2
	}
	daemonAlive := boolFromAny(daemonStatus["daemon_alive"])
	var daemonDownReason any
	if !daemonAlive {
		daemonDownReason = "Daemon process is not running. Start the daemon to dispatch queued work."
		if startErr := lastDaemonStartError(); startErr != "" {
			daemonDownReason = "Last daemon start failed: " + startErr
		}
	}
	return &serveDaemonStatus{
		Connected:                  true,
		Addr:                       s.addr,
		ActiveRuns:                 active,
		MaxActiveRuns:              limit,
		QueuedTasks:                queued,
		LastPollAt:                 nullIfBlank(snap.project.LastPollAt),
		StateRoot:                  DefaultStateRoot(),
		ProjectCount:               intFromAny(daemonStatus["projects"]),
		Projects:                   projects,
		CrashLoop:                  daemonStatus["crashLoop"],
		InvariantCircuit:           daemonStatus["invariantCircuit"],
		DiskPressure:               diskPressureStatusFromAny(daemonStatus["disk_pressure"]),
		DaemonAlive:                daemonAlive,
		DaemonDownReason:           daemonDownReason,
		DaemonPID:                  intFromAny(daemonStatus["daemon_pid"]),
		DaemonStartedAt:            nullIfBlank(stringValue(daemonStatus["daemon_started_at"])),
		DaemonLastPollAt:           nullIfBlank(stringValue(daemonStatus["daemon_last_poll_at"])),
		PersistentEscalationBanner: snap.openP0Escalation,
	}
}

func (s *serveServer) handleDigest(w http.ResponseWriter, r *http.Request) {
	since, sinceOverride, err := digestSinceFromQuery(r.URL.Query().Get("since"))
	if err != nil {
		serveJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	project, err := s.projectForSnapshot(strings.TrimSpace(r.URL.Query().Get("project")))
	if err != nil {
		serveJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	vaultPath := firstNonEmpty(strings.TrimSpace(project.VaultRoot), s.vaultPath)
	digest, err := buildTuskerDigest(vaultPath, s.store, digestBuildOptions{
		Since:         since,
		SinceOverride: sinceOverride,
		Now:           s.now(),
	})
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	serveJSON(w, http.StatusOK, digest)
}

func (s *serveServer) handleProjects(w http.ResponseWriter, r *http.Request) {
	loadedProjects, err := loadRegisteredProjects(s.store, registeredProjectLoadOptions{MetadataOnly: true, LoadDisabled: true})
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	projects := loadedRegisteredProjects(loadedProjects)
	if len(projects) == 0 {
		project, projectErr := s.projectForSnapshot("")
		if projectErr != nil {
			serveJSON(w, http.StatusInternalServerError, map[string]any{"error": projectErr.Error()})
			return
		}
		projects = []RegisteredProject{project}
	}
	allRuns, _ := s.store.ListRuns()
	runsByProject := make(map[string][]RunStatus)
	for _, run := range allRuns {
		runsByProject[run.ProjectID] = append(runsByProject[run.ProjectID], run)
	}
	target := strings.TrimSpace(r.URL.Query().Get("project"))
	groups := groupRegisteredProjects(projects)
	registry := inspectRegisteredProjectRegistry(projects)
	registryPreview := serveRegistryPreview{
		DuplicatePathAliases:  registry.DuplicatePathAliases,
		RelatedWorktreeGroups: registry.RelatedWorktreeGroups,
		MissingRegistrations:  registry.MissingRegistrations,
		SeparateRepositoryIDs: registry.SeparateRepositoryIDs,
	}
	items := make([]serveProjectSummary, 0, len(groups))
	for _, group := range groups {
		if target != "" && target != group.ID && !registeredProjectGroupContains(group, target) {
			continue
		}
		project := group.Checkouts[0]
		demo := false
		visible := false
		active := 0
		var worst any
		needsCount := 0
		checkouts := make([]serveCheckoutSummary, 0, len(group.Checkouts))
		for checkoutIndex, checkout := range group.Checkouts {
			demo = demo || registeredProjectDemo(checkout)
			visible = visible || checkout.Visible
			checkoutActive := 0
			for _, run := range runsByProject[checkout.ProjectID] {
				if !isDispatchingLeaseState(run.LeaseState) {
					continue
				}
				active++
				checkoutActive++
				worst = serveWorstLiveness(worst, serveRunLiveness(run, s.now()))
			}
			if cached, ok := s.cachedNeedsCount(checkout.ProjectID); ok {
				needsCount += cached
			}
			label := filepath.Base(checkout.RepoRoot)
			if checkoutIndex == 0 {
				label = "Primary checkout"
			}
			facts := inspectRegisteredCheckout(checkout, label, checkoutActive)
			checkouts = append(checkouts, serveCheckoutSummary{
				ID: facts.ID, Label: facts.Label, RepoRoot: facts.RepoRoot, VaultRoot: facts.VaultRoot,
				AutomationEnabled: checkout.Enabled, AutomationSource: "Project runtime",
				Branch: facts.Branch, Head: facts.Head, Git: facts.Git, Detached: facts.Detached,
				Available: facts.Available, Activity: facts.Activity, ActiveRuns: facts.ActiveRuns,
				Health: facts.Health, Error: facts.Error,
			})
		}
		wf := defaultWorkflow()
		if cached, ok := s.cachedSnapshotForProject(project.ProjectID); ok {
			wf = cached.workflow
		}
		items = append(items, serveProjectSummary{
			ID: group.ID, LogicalID: group.ID, Name: group.Name,
			RepoRoot: project.RepoRoot, VaultRoot: project.VaultRoot,
			Visible:                 visible,
			Demo:                    demo,
			Checkouts:               checkouts,
			RegistryPreview:         registryPreview,
			AutomationEnabled:       project.Enabled,
			AutomationSource:        "Project runtime",
			DispatchScope:           wf.DispatchScope,
			WorkspaceMode:           string(workspaceStrategyFromWorkflow(wf.Workspace.Strategy)),
			MaxActiveRunsPerProject: wf.Runtime.MaxActiveRunsPerProject,
			Health:                  string(project.Health), LastError: nullIfBlank(project.LastError),
			NeedsCount: needsCount, ActiveRuns: active, WorstLiveness: worst,
			DaemonConnected: true, LastPollAt: nullIfBlank(project.LastPollAt),
			Reconciliation: func() adaptiveProjectReconcileStatus {
				if s.reconcileStatus == nil {
					return adaptiveProjectReconcileStatus{}
				}
				return s.reconcileStatus(project.ProjectID)
			}(),
		})
	}
	serveJSON(w, http.StatusOK, items)
}

// registeredProjectDemo reports whether the registration carries the demo
// ownership marker. Demo projects stay listed in navigation; the marker only
// adds the "demo" label to the project payload.
func registeredProjectDemo(project RegisteredProject) bool {
	return fileExists(filepath.Join(project.VaultRoot, "demo", "manifest.json"))
}

func registeredProjectGroupContains(group registeredProjectGroup, projectID string) bool {
	for _, checkout := range group.Checkouts {
		if checkout.ProjectID == projectID {
			return true
		}
	}
	return false
}

func (s *serveServer) handleNeeds(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	serveJSON(w, http.StatusOK, snap.needs)
}

type serveSummary struct {
	Attention    int    `json:"attention"`
	Review       int    `json:"review"`
	Running      int    `json:"running"`
	FailedRecent int    `json:"failed_recent"`
	GeneratedAt  string `json:"generated_at"`
}

func (s *serveServer) handleSummary(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	maxAttempts := snap.workflow.Retry.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultRetryMaxAttempts
	}
	review := 0
	running := 0
	failed := 0
	for _, task := range snap.tasks {
		if strings.EqualFold(stringField(task.Data, "status"), "review") {
			review++
		}
	}
	for _, run := range snap.runs {
		if isDispatchingLeaseState(run.LeaseState) {
			running++
		}
		if serveTerminalFailure(run, maxAttempts) {
			failed++
		}
	}
	serveJSON(w, http.StatusOK, serveSummary{
		Attention: serveAttentionCount(snap), Review: review, Running: running,
		FailedRecent: failed, GeneratedAt: s.now().Format(time.RFC3339Nano),
	})
}

func serveAttentionCount(snap serveSnapshot) int {
	count := 0
	for _, task := range snap.tasks {
		for _, gate := range serveUnsatisfiedGatesForTask(snap, stringField(task.Data, "id")) {
			if serveHumanOwner(gate.Owner) {
				count++
			}
		}
		if serveReworkCount(task) >= 2 {
			count++
		}
	}
	maxAttempts := snap.workflow.Retry.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultRetryMaxAttempts
	}
	for _, run := range snap.runs {
		if serveTerminalFailure(run, maxAttempts) {
			count++
		}
	}
	return count
}

func (s *serveServer) handleRuns(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	out := []serveRunSummary{}
	const defaultLimit, hardLimit = 100, 500
	limit := defaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed > 0 {
			limit = minInt(parsed, hardLimit)
		}
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("cursor")); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed >= 0 {
			offset = parsed
		}
	}
	includeAll := parseTruthyQuery(r.URL.Query().Get("all"))
	filtered := make([]RunStatus, 0, len(snap.runs))
	for _, run := range snap.runs {
		// A retired run is a cleared record: it leaves the board so an
		// acknowledged failure stays gone. Its history is still reachable via
		// GET /api/runs/<task-id> for anyone who wants the trail.
		if serveRunRetired(run) {
			continue
		}
		if !includeAll && serveRunHiddenByDefault(run) {
			continue
		}
		filtered = append(filtered, run)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].ProjectID != filtered[j].ProjectID {
			return filtered[i].ProjectID < filtered[j].ProjectID
		}
		if filtered[i].RecordID != filtered[j].RecordID {
			return filtered[i].RecordID < filtered[j].RecordID
		}
		return filtered[i].UpdatedAt < filtered[j].UpdatedAt
	})
	if offset > len(filtered) {
		offset = len(filtered)
	}
	end := minInt(offset+limit, len(filtered))
	questions, err := s.store.ListOpenAgentQuestionsForProject(snap.projectID)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	questionsByTask := map[string][]AgentMessage{}
	for _, question := range questions {
		questionsByTask[question.OriginTaskID] = append(questionsByTask[question.OriginTaskID], question)
	}
	activityBudget := int64(1 << 20)
	for _, run := range filtered[offset:end] {
		summary, _, summaryErr := s.runSummaryCheckedWithFacts(snap, run, true, &activityBudget, questionsByTask[firstNonEmpty(run.ItemID, run.RecordID)])
		if summaryErr != nil {
			serveJSON(w, http.StatusInternalServerError, map[string]any{"error": summaryErr.Error()})
			return
		}
		out = append(out, summary)
	}
	truncated := end < len(filtered)
	w.Header().Set("X-Tusker-Truncated", strconv.FormatBool(truncated))
	if truncated {
		w.Header().Set("X-Tusker-Next-Cursor", strconv.Itoa(end))
	}
	serveJSON(w, http.StatusOK, out)
}

func (s *serveServer) handleRun(w http.ResponseWriter, r *http.Request, taskID string) {
	snap, err := s.loadFreshSnapshotForProject(strings.TrimSpace(r.URL.Query().Get("project")))
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	taskID = strings.TrimSpace(taskID)
	current, err := serveCurrentRun(s.store, snap.projectID, taskID)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if current == nil {
		serveJSON(w, http.StatusNotFound, map[string]any{"error": "run not found"})
		return
	}
	run := *current
	snap, err = serveFreshRunNotes(snap, run)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	summary, facts, summaryErr := s.runSummaryCheckedWithFacts(snap, run, false, nil)
	if summaryErr != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": summaryErr.Error()})
		return
	}
	attempts, attemptsTruncated := facts.attempts, facts.attemptsTruncated
	sort.Slice(attempts, func(i, j int) bool { return attempts[i].StartedAt < attempts[j].StartedAt })
	auth, authErr := s.store.LatestRunAuthorization(run.ProjectID, run.RecordID)
	if authErr != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": authErr.Error()})
		return
	}
	identity := facts.identity
	session, sessionErr := s.store.LatestSession(run.ProjectID, run.RecordID, run.Runner)
	if sessionErr != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": sessionErr.Error()})
		return
	}
	delivery := serveRunDelivery{Summary: run.FinalSummary, Verification: run.LogsSummary, ProofStatus: "pending", Artifact: run.ApplyRef}
	if task, found := snap.notesByID[firstNonEmpty(run.ItemID, run.RecordID)]; found {
		delivery.ProofStatus = firstNonEmpty(stringField(task.Data, "proof_status"), "pending")
	}
	detail := serveRunDetail{serveRunSummary: summary, WorkspacePath: summary.WorkspacePath, Attempts: []serveAttempt{}, Authorization: auth, Identity: identity, Session: session, Resume: resumeCapability(&run, session), Delivery: delivery}
	intent, intentErr := loadRunSessionControlIntent(s.store, run.ProjectID, run.RecordID)
	if intentErr != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": intentErr.Error()})
		return
	}
	if intent != nil && (intent.State == runSessionControlPending || intent.State == runSessionControlUnknown || intent.State == runSessionControlQueued) {
		detail.Controls.Pending = intent
	}
	wave := Note{}
	if task, found := snap.notesByID[firstNonEmpty(run.ItemID, run.RecordID)]; found {
		wave = snap.notesByID[stringField(task.Data, "wave")]
	}
	recoveryContext := &runRecoveryReadContext{index: serveSnapshotIndex(snap), task: snap.notesByID[firstNonEmpty(run.ItemID, run.RecordID)], workflow: snap.workflowFile, material: newWaveMaterialReadContext()}
	// Replace the two current lifecycle records in the request's index too.
	if recoveryContext.task.Data != nil {
		recoveryContext.index.Tasks[stringField(recoveryContext.task.Data, "id")] = recoveryContext.task
	}
	if wave.Data != nil {
		recoveryContext.index.Waves[stringField(wave.Data, "id")] = wave
	}
	for _, action := range []string{"say", "answer", "reconnect", "continue", "recover_context", "pause", "stop", "interrupt", "start_fresh"} {
		detail.Controls.Capabilities = append(detail.Controls.Capabilities, s.runActionCapabilityWithState(action, snap.project, wave, run, intent, summary.OperatorState, recoveryContext))
	}
	detail.Controls.Capabilities = append(detail.Controls.Capabilities, s.redriveCapability(snap.notesByID[firstNonEmpty(run.ItemID, run.RecordID)], run))
	for i, attempt := range attempts {
		detail.Attempts = append(detail.Attempts, serveAttempt{
			ID:          attempt.AttemptID,
			N:           i + 1,
			Runner:      firstNonEmpty(attempt.Runner, run.Runner),
			Lane:        serveLane(firstNonEmpty(attempt.Lane, run.Lane)),
			Outcome:     s.serveAttemptOutcome(run, attempt),
			DurationSec: serveDurationSec(attempt.StartedAt, firstNonEmpty(attempt.FinishedAt, run.UpdatedAt), s.now()),
			StartedAt:   attempt.StartedAt,
			FinishedAt:  attempt.FinishedAt,
		})
	}
	detail.Events = serveRunDisplayEvents(serveRunEventsFromTails(facts.tails))
	if attemptsTruncated {
		w.Header().Set("X-Tusker-Attempts-Truncated", "true")
	}
	serveJSON(w, http.StatusOK, detail)
}

// handleRunRedrive maps the run-detail Retry control to `tusker runs restart --requeue`. It
// guards on canonical task status first: a review/done task has no execution to
// redrive, so it returns a visible refusal instead of requeuing into the
// daemon's silent retire. A redrivable task is requeued and reported as such.
// The response always carries a reason so the UI can never swallow the result.
func (s *serveServer) handleRunRedrive(w http.ResponseWriter, r *http.Request, taskID string, body serveActionBody) {
	actor, actorErr := s.serveOperatorActor(body, "serve run redrive")
	if actorErr != nil {
		status, result := serveOperatorActorResult("tusker runs restart --requeue", actorErr)
		serveJSON(w, status, serveRedriveResult{Refused: true, TaskID: strings.TrimSpace(taskID), Reason: result.Reason, Issue: result.Issue})
		return
	}
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	taskID = strings.TrimSpace(taskID)
	run, ok := serveFindRun(snap.runs, taskID)
	if !ok {
		serveJSON(w, http.StatusNotFound, serveRedriveResult{TaskID: taskID, Reason: "no run found for this task"})
		return
	}
	rawStatus := ""
	if task, ok := snap.notesByID[taskID]; ok {
		rawStatus = stringField(task.Data, "status")
	}
	result := serveRedriveResult{
		TaskID:          taskID,
		CanonicalStatus: strings.ToLower(strings.TrimSpace(rawStatus)),
		LeaseState:      run.LeaseState,
	}
	if capability := s.redriveCapability(snap.notesByID[taskID], run); !capability.Available {
		result.Refused = true
		result.Reason = capability.Reason
		serveJSON(w, http.StatusOK, result)
		return
	}
	reason := "operator redrive from serve"
	if err := serveRedriveRun(s.store, &run, actor, reason, s.now()); err != nil {
		serveJSON(w, http.StatusInternalServerError, serveRedriveResult{TaskID: taskID, Reason: "redrive failed: " + err.Error()})
		return
	}
	_ = sendDaemonControlOneWay(DefaultStateRoot(), daemonControlRequest{Command: "reconcile_project", ProjectID: run.ProjectID, Cause: "run_redrive", Changes: []daemonControlChange{{ID: run.RecordID, Kind: "run"}}}, 250*time.Millisecond)
	result.OK = true
	result.Requeued = true
	result.LeaseState = run.LeaseState
	result.Reason = "redrive requested — attempt window reset; the daemon will spawn a fresh attempt"
	s.refreshProjectRuntimeSnapshot(snap.projectID)
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleRunRecovery(w http.ResponseWriter, r *http.Request, taskID string, body serveActionBody) {
	actor, err := s.serveOperatorActor(body, "serve run recovery")
	if err != nil {
		serveJSON(w, http.StatusForbidden, serveRecoveryResult{Refused: true, TaskID: taskID, Action: body.string("action"), Reason: err.Error()})
		return
	}
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, serveRecoveryResult{Refused: true, TaskID: taskID, Reason: err.Error()})
		return
	}
	task, ok := snap.notesByID[strings.TrimSpace(taskID)]
	if !ok {
		serveJSON(w, http.StatusNotFound, serveRecoveryResult{Refused: true, TaskID: taskID, Reason: "task not found"})
		return
	}
	action := body.string("action")
	if action == "continue" || action == "recover_context" {
		run, found := serveFindRun(snap.runs, taskID)
		if !found {
			serveJSON(w, http.StatusNotFound, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: "run not found"})
			return
		}
		wave := snap.notesByID[stringField(task.Data, "wave")]
		capability := s.runActionCapability(action, snap.project, wave, run, nil)
		if !capability.Available {
			serveJSON(w, http.StatusConflict, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: capability.Reason})
			return
		}
		var result serveRecoveryResult
		var recoveryErr error
		if action == "continue" {
			var continued runSayResult
			continued, recoveryErr = continueRuntimeRun(s.store, snap.project, task, wave, run, actor, "", s.now())
			result = continued.Continuation
		} else {
			result, recoveryErr = queueOutcomeUnknownContextRecovery(s.store, task, wave, run, actor, s.now())
		}
		if recoveryErr != nil {
			serveJSON(w, http.StatusConflict, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: recoveryErr.Error()})
			return
		}
		if result.Admitted {
			cause := "run_session_continue"
			if action == "recover_context" {
				cause = "run_context_recovery"
			}
			_ = sendDaemonControlOneWay(DefaultStateRoot(), daemonControlRequest{Command: "reconcile_project", ProjectID: run.ProjectID, Cause: cause, Changes: []daemonControlChange{{ID: run.RecordID, Kind: "run"}}}, 250*time.Millisecond)
			s.refreshProjectRuntimeSnapshot(snap.projectID)
		}
		serveJSON(w, http.StatusOK, result)
		return
	}
	if action == "recover_unknown" {
		run, found := serveFindRun(snap.runs, taskID)
		if !found {
			serveJSON(w, http.StatusNotFound, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: "run not found"})
			return
		}
		wave := snap.notesByID[stringField(task.Data, "wave")]
		result, recoveryErr := queueOutcomeUnknownRecovery(s.store, task, wave, run, actor, s.now())
		if recoveryErr != nil {
			serveJSON(w, http.StatusConflict, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: recoveryErr.Error()})
			return
		}
		if result.Admitted {
			_ = sendDaemonControlOneWay(DefaultStateRoot(), daemonControlRequest{Command: "reconcile_project", ProjectID: run.ProjectID, Cause: "outcome_unknown_recovery", Changes: []daemonControlChange{{ID: run.RecordID, Kind: "run"}}}, 250*time.Millisecond)
			s.refreshProjectRuntimeSnapshot(snap.projectID)
		}
		serveJSON(w, http.StatusOK, result)
		return
	}
	if action == "rerun_checks" {
		run, ok := serveFindRun(snap.runs, taskID)
		if !ok {
			serveJSON(w, http.StatusNotFound, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: "run not found"})
			return
		}
		result, recoveryErr := recoverVerificationChecks(snap.project.VaultRoot, s.store, run.ProjectID, taskID, actor, snap.workflow.Retry.MaxAttempts, s.now())
		if recoveryErr != nil {
			serveJSON(w, http.StatusConflict, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Lane: "verify", Reason: recoveryErr.Error()})
			return
		}
		if result.Admitted {
			_ = sendDaemonControlOneWay(DefaultStateRoot(), daemonControlRequest{Command: "reconcile_project", ProjectID: run.ProjectID, Cause: "verification_recovery", Changes: []daemonControlChange{{ID: run.RecordID, Kind: "run"}}}, 250*time.Millisecond)
			s.refreshProjectSnapshot(snap.projectID)
		}
		serveJSON(w, http.StatusOK, result)
		return
	}
	if action == "adopt_completed" {
		// Adoption exists for work present in the registered checkout with no
		// submitted run workspace, so it is deliberately not gated on a run.
		// The snapshot's project ID stands in for run.ProjectID.
		result, recoveryErr := adoptCompletedWork(snap.project.VaultRoot, s.store, snap.projectID, strings.TrimSpace(taskID), actor, snap.workflow.Retry.MaxAttempts, s.now())
		if recoveryErr != nil {
			serveJSON(w, http.StatusConflict, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: recoveryErr.Error()})
			return
		}
		if result.Admitted {
			_ = sendDaemonControlOneWay(DefaultStateRoot(), daemonControlRequest{Command: "reconcile_project", ProjectID: snap.projectID, Cause: "adopt_completed", Changes: []daemonControlChange{{ID: strings.TrimSpace(taskID), Kind: "task"}}}, 250*time.Millisecond)
			s.refreshProjectSnapshot(snap.projectID)
		}
		serveJSON(w, http.StatusOK, result)
		return
	}
	if action != "retry_review" {
		serveJSON(w, http.StatusOK, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: "unsupported recovery action"})
		return
	}
	run, ok := serveFindRun(snap.runs, taskID)
	if !ok {
		serveJSON(w, http.StatusNotFound, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: "run not found"})
		return
	}
	wave, ok := snap.notesByID[stringField(task.Data, "wave")]
	if !ok {
		serveJSON(w, http.StatusOK, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: "task wave not found"})
		return
	}
	result, recoveryErr := queueReviewRecovery(s.store, task, wave, run, actor, snap.workflow.Retry.MaxAttempts, s.now())
	if recoveryErr != nil {
		serveJSON(w, http.StatusConflict, serveRecoveryResult{Refused: true, TaskID: taskID, Action: action, Reason: recoveryErr.Error()})
		return
	}
	if result.Admitted {
		_ = sendDaemonControlOneWay(DefaultStateRoot(), daemonControlRequest{Command: "reconcile_project", ProjectID: run.ProjectID, Cause: "review_recovery", Changes: []daemonControlChange{{ID: run.RecordID, Kind: "run"}}}, 250*time.Millisecond)
		s.refreshProjectRuntimeSnapshot(snap.projectID)
	}
	serveJSON(w, http.StatusOK, result)
}

func (s *serveServer) handleEpics(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	serveJSON(w, http.StatusOK, serveEpics(snap))
}

func (s *serveServer) handleWaves(w http.ResponseWriter, r *http.Request) {
	view := r.URL.Query().Get("view")
	if view != "" && view != "list" {
		serveJSON(w, http.StatusBadRequest, map[string]any{"error": "unknown view"})
		return
	}
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	context := newWaveMaterialReadContext()
	if view == "list" {
		serveJSON(w, http.StatusOK, s.attachWaveListRecovery(serveWaveList(snap, context), snap, context))
		return
	}
	serveJSON(w, http.StatusOK, s.attachWaveRecovery(serveWaves(snap, context), snap, context))
}

func (s *serveServer) handleWave(w http.ResponseWriter, r *http.Request, id string) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	id = strings.TrimSpace(id)
	for _, wave := range snap.waves {
		if stringField(wave.Data, "id") == id {
			context := newWaveMaterialReadContext()
			summary := serveWaveSummaryFor(snap, wave, context)
			serveJSON(w, http.StatusOK, s.attachWaveRecovery([]serveWaveSummary{summary}, snap, context)[0])
			return
		}
	}
	serveJSON(w, http.StatusNotFound, map[string]any{"error": "wave not found"})
}

func (s *serveServer) handleTasks(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	out := []serveTaskCapsule{}
	for _, task := range snap.tasks {
		out = append(out, serveTaskCapsuleFor(snap, task))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	serveJSON(w, http.StatusOK, s.attachTaskRecovery(out, snap))
}

func (s *serveServer) handleTask(w http.ResponseWriter, r *http.Request, id string) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	task, ok := snap.notesByID[strings.TrimSpace(id)]
	if !ok || serveNoteKind(task) != "task" {
		serveJSON(w, http.StatusNotFound, map[string]any{"error": "task not found"})
		return
	}
	detail := s.taskDetailFor(snap, task)
	serveJSON(w, http.StatusOK, detail)
}

// taskDetailFor keeps task reads and post-action refreshes on the same contract.
func (s *serveServer) taskDetailFor(snap serveSnapshot, task Note) serveTaskDetail {
	detail := serveTaskDetail{
		serveTaskCapsule:       serveTaskCapsuleFor(snap, task),
		StateRevision:          stringField(task.Data, "state_rev"),
		Architect:              stringField(task.Data, "architect"),
		Origin:                 stringField(task.Data, "origin"),
		AuthoredWorkLevel:      stringField(task.Data, "work_level"),
		AuthoredReviewLevel:    stringField(task.Data, "review_level"),
		AuthoredReviewReason:   stringField(task.Data, "review_reason"),
		AuthoredExecuteProfile: stringField(task.Data, "execute_profile"),
		AuthoredReviewProfile:  stringField(task.Data, "review_profile"),
		EffectiveExecute:       routePreviewForNote(task, snap.workflow, runLaneExecute),
		EffectiveReview:        routePreviewForNote(task, snap.workflow, runLaneReview),
		Body:                   task.Body,
		Intent:                 sectionContent(task.Body, "## Intent"),
		Acceptance:             serveAcceptanceRowsMarkingStale(firstNonEmpty(strings.TrimSpace(snap.project.VaultRoot), s.vaultPath), task),
		NonGoals:               serveBullets(sectionContent(task.Body, "## Non-goals")),
		Verification:           serveVerificationRows(task),
		Evidence:               serveEvidenceCards(snap, task),
		ArtifactsKeep:          boolField(task.Data, "artifacts_keep"),
		ArtifactsAvailability:  stringField(task.Data, "artifacts_availability"),
		ArtifactsExpiredAt:     stringField(task.Data, "artifacts_expired_at"),
		KnowledgeDelta:         sectionContent(task.Body, "## Knowledge delta"),
		Deps:                   serveTaskDeps(snap, task),
		Gates:                  serveGatesForTask(snap, stringField(task.Data, "id")),
		HumanAction:            serveHumanActionForTask(snap, task),
		HumanActions:           serveHumanActionsForTask(snap, task),
		RunHistory:             serveRunHistory(s, snap, stringField(task.Data, "id")),
	}
	detail.AgentAccessApprovals, _ = s.store.ListAgentAccessApprovals(snap.projectID, stringField(task.Data, "id"))
	detail.Contacts, _ = s.store.AgentContacts(snap.projectID, stringField(task.Data, "id"))
	if len(detail.Contacts) == 0 {
		detail.Contacts = authoredAgentContacts(task)
	}
	identity, identityErr := TaskAuthoringIdentityForTask(s.store, snap.projectID, task)
	detail.AuthoringProvenance, detail.ContactBindings = identity.Provenance, identity.Contacts
	if identityErr != nil {
		detail.IdentityError = identityErr.Error()
	}
	detail.Messages, _ = s.store.ListAgentMessagesForTask(snap.projectID, stringField(task.Data, "id"))
	if directive, directiveErr := s.store.RunDirective(snap.projectID, trackerRecordID(task)); directiveErr == nil && directive != nil {
		detail.RunDirective = &serveRunDirective{State: directive.State, Actor: directive.Actor, CreatedAt: directive.CreatedAt, ExpiresAt: directive.ExpiresAt, Reason: directive.Reason}
	}
	// Task reads and post-action refreshes share this contract, so settled
	// state always carries the same recovery projection.
	idx, runs, rctx := s.attachRecoveryInputs(snap)
	waveAuth := map[string]string{}
	for _, wave := range snap.waves {
		state, _ := serveWaveAuthorizationState(snap, idx, wave, rctx.material)
		waveAuth[stringField(wave.Data, "id")] = state
	}
	detail.Recovery = s.recoveryForTask(task, snap, idx, runs, waveAuth, rctx)
	return detail
}

func (s *serveServer) handleRoster(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	rows := []map[string]any{}
	edges := []map[string]any{}
	for _, run := range snap.runs {
		taskID := firstNonEmpty(run.ItemID, run.RecordID)
		row := map[string]any{
			"id":            firstNonEmpty(run.Runner, "runner") + ":" + taskID,
			"runner":        run.Runner,
			"projectId":     firstNonEmpty(run.ProjectID, snap.projectID),
			"taskId":        taskID,
			"workingOn":     nil,
			"blockedOn":     nil,
			"handingOffTo":  nil,
			"lastEventAt":   nullIfBlank(run.LastEventAt),
			"leaseState":    run.LeaseState,
			"attemptCount":  run.AttemptCount,
			"workspacePath": nullIfBlank(run.WorkspacePath),
		}
		if isDispatchingLeaseState(run.LeaseState) {
			row["workingOn"] = taskID
		}
		if strings.TrimSpace(run.LastError) != "" && !isDispatchingLeaseState(run.LeaseState) {
			row["blockedOn"] = taskID
		}
		if serveLane(run.Lane) == "execute" && serveRunOutcome(run, s.now()) == "succeeded" {
			row["handingOffTo"] = "reviewer"
			edges = append(edges, map[string]any{"from": row["id"], "to": "reviewer:" + taskID, "kind": "runner-reviewer"})
		}
		rows = append(rows, row)
	}
	serveJSON(w, http.StatusOK, map[string]any{"rows": rows, "edges": edges})
}

func serveEpics(snap serveSnapshot) []serveEpicSummary {
	epics := map[string]serveEpicSummary{}
	for _, epic := range snap.epics {
		id := stringField(epic.Data, "id")
		if id == "" {
			continue
		}
		epics[id] = serveEpicSummary{ID: id, Title: stringField(epic.Data, "title"), Counts: serveEmptyStatusCounts()}
	}
	for _, task := range snap.tasks {
		epicID := firstNonEmpty(stringField(task.Data, "epic"), "NONE")
		item, ok := epics[epicID]
		if !ok {
			item = serveEpicSummary{ID: epicID, Title: epicID, Counts: serveEmptyStatusCounts()}
		}
		status := serveTaskStatus(snap, task)
		item.Counts[status]++
		epics[epicID] = item
	}
	out := []serveEpicSummary{}
	for _, item := range epics {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func serveWaveList(snap serveSnapshot, contexts ...*waveMaterialReadContext) []serveWaveListItem {
	context := sharedWaveMaterialReadContext(contexts)
	out := make([]serveWaveListItem, 0, len(snap.waves))
	idx := serveSnapshotIndex(snap)
	runs := serveRunsByTask(snap.runs)
	cfg, now := loadLifecycleConfig(snap.project.VaultRoot), time.Now().UTC()
	for _, wave := range snap.waves {
		members := normalizeList(wave.Data["members"])
		count, done, review, inReview, cancelled := 0, 0, 0, 0, 0
		live := false
		for _, id := range members {
			if task, ok := snap.notesByID[id]; ok && serveNoteKind(task) == "task" {
				count++
				status := strings.ToLower(strings.TrimSpace(stringField(task.Data, "status")))
				if status != "done" && status != "closed" && status != "review" && status != "cancelled" && status != "superseded" {
					status = serveTaskStatus(snap, task)
				}
				if status == "done" || status == "closed" {
					done++
				}
				if status == "review" || status == "done" || status == "closed" {
					review++
				}
				if status == "review" {
					inReview++
				}
				if status == "cancelled" || status == "superseded" {
					cancelled++
				}
				if run, ok := runs[id]; ok && status != "done" && status != "review" && status != "cancelled" && status != "closed" && status != "superseded" && runConsumesDispatchCapacity(run) {
					live = true
				}
			}
		}
		auth, _ := serveWaveAuthorizationState(snap, idx, wave, context)
		out = append(out, serveWaveListItem{
			ID: stringField(wave.Data, "id"), Title: stringField(wave.Data, "title"),
			Summary: stringField(wave.Data, "summary"), Status: stringField(wave.Data, "status"),
			Authorization: auth,
			LandedAt:      nullIfBlank(stringField(wave.Data, "landed_at")),
			MemberCount:   count, DoneCount: done, ReviewCount: inReview, CancelledCount: cancelled, LiveRun: live, ReviewWait: count > 0 && review == count && done < count,
			State: aggregateWaveState(serveWaveMemberStates(snap, wave)),
		})
		touched, ok := waveLastTouched(wave, idx.Tasks)
		out[len(out)-1].LastTouched = formatTouched(touched, ok)
		out[len(out)-1].Dormant = !live && waveDormant(wave, idx.Tasks, now, cfg)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func serveWaves(snap serveSnapshot, contexts ...*waveMaterialReadContext) []serveWaveSummary {
	context := sharedWaveMaterialReadContext(contexts)
	idx, runs := serveSnapshotIndex(snap), serveRunsByTask(snap.runs)
	out := []serveWaveSummary{}
	for _, wave := range snap.waves {
		out = append(out, serveWaveSummaryForWithInputs(snap, wave, idx, runs, context))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func serveWaveSummaryFor(snap serveSnapshot, wave Note, contexts ...*waveMaterialReadContext) serveWaveSummary {
	return serveWaveSummaryForWithInputs(snap, wave, serveSnapshotIndex(snap), serveRunsByTask(snap.runs), sharedWaveMaterialReadContext(contexts))
}

func serveWaveSummaryForWithInputs(snap serveSnapshot, wave Note, idx v7Index, runs map[string]RunStatus, context *waveMaterialReadContext) serveWaveSummary {
	counts := serveEmptyStatusCounts()
	members := []serveWaveTaskSummary{}
	for _, taskID := range normalizeList(wave.Data["members"]) {
		task, ok := snap.notesByID[taskID]
		if !ok || serveNoteKind(task) != "task" {
			continue
		}
		group := serveWaveTaskGroup(snap, task)
		counts[group]++
		members = append(members, serveWaveTaskSummary{
			ID:               taskID,
			Title:            stringField(task.Data, "title"),
			Group:            group,
			Status:           stringField(task.Data, "status"),
			Proof:            firstNonEmpty(stringField(task.Data, "proof_status"), "pending"),
			WorkLevel:        stringField(task.Data, "work_level"),
			EffectiveExecute: routePreviewForNote(task, snap.workflow, runLaneExecute),
			EffectiveReview:  routePreviewForNote(task, snap.workflow, runLaneReview),
			State:            serveTaskStateFor(snap, task),
		})
	}
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })
	states := make([]taskState, 0, len(members))
	for _, member := range members {
		states = append(states, member.State)
	}
	idx, authorization := serveCachedProjectedWave(snap, idx, wave, context)
	return serveWaveSummary{
		ID:              stringField(wave.Data, "id"),
		Title:           stringField(wave.Data, "title"),
		ExpectedOutcome: stringField(wave.Data, "summary"),
		Body:            wave.Body,
		Status:          stringField(wave.Data, "status"),
		LandedAt:        nullIfBlank(stringField(wave.Data, "landed_at")),
		MemberIDs:       normalizeList(wave.Data["members"]),
		Members:         members,
		Counts:          counts,
		Authorization:   authorization,
		Brief:           buildWaveBriefWithRuns(idx, wave, runs),
		State:           aggregateWaveState(states),
	}
}

// serveRecoveryContext carries the per-request self-service facts so every
// wave/task projection in one response shares one schedule read, one
// escalation read, one daemon-freshness read, and one directive list.
type serveRecoveryContext struct {
	material     *waveMaterialReadContext
	now          time.Time
	schedule     SelfServiceReconcileSchedule
	scheduleOK   bool
	overdue      bool
	overdueCause string
	escalations  []SelfServiceRepairEscalation
	lastPoll     string
	daemonStale  bool
	daemonAbsent bool
	directives   map[string]RunDirective
}

func serveEscalationsForRecord(escalations []SelfServiceRepairEscalation, recordID string) []SelfServiceRepairEscalation {
	var matched []SelfServiceRepairEscalation
	for _, escalation := range escalations {
		if escalation.RecordID == recordID {
			matched = append(matched, escalation)
		}
	}
	return matched
}

func (s *serveServer) newServeRecoveryContext(projectID string, now time.Time) serveRecoveryContext {
	rctx := serveRecoveryContext{now: now.UTC(), directives: map[string]RunDirective{}, material: newWaveMaterialReadContext()}
	if schedule, ok := loadSelfServiceReconcileSchedule(s.store, projectID); ok {
		rctx.schedule, rctx.scheduleOK = schedule, true
		if overdue, _, _ := selfServiceScheduleOverdue(schedule, now); overdue {
			rctx.overdue = true
			rctx.overdueCause = "Scheduled reconciliation is overdue since " + schedule.NextDueAt + "."
		}
	}
	if s.store != nil {
		if all, err := s.store.ListSelfServiceRepairEscalations(); err == nil {
			for _, escalation := range all {
				if escalation.ProjectID == projectID {
					rctx.escalations = append(rctx.escalations, escalation)
				}
			}
		}
		if lastPoll, err := s.store.GetSetting("daemon_last_poll_at"); err == nil {
			rctx.lastPoll = strings.TrimSpace(lastPoll)
			if rctx.lastPoll == "" {
				rctx.daemonAbsent = true
			} else if pollAt, err := serveParsePollTime(rctx.lastPoll); err == nil {
				rctx.daemonStale = now.UTC().Sub(pollAt) > doctorDaemonStaleAfter
			}
		}
		if directives, err := s.store.ListActiveRunDirectives(projectID, now); err == nil {
			for _, directive := range directives {
				rctx.directives[directive.RecordID] = directive
			}
		}
	}
	return rctx
}

func serveParsePollTime(value string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(value)); err == nil {
		return parsed, nil
	}
	return time.Parse(time.RFC3339, strings.TrimSpace(value))
}

func serveRecoveryCapabilitiesFor() serveRecoveryCapabilities {
	return serveRecoveryCapabilities{
		SafeRepair:       false,
		SafeRepairReason: "bounded safe repair is daemon-applied under existing authority; the server exposes no manual repair mutation",
	}
}

// serveSnapshotIndex rebuilds the operational note index shared by the wave
// summary and the recovery projection so both read one consistent view.
func serveSnapshotIndex(snap serveSnapshot) v7Index {
	idx := v7Index{Tasks: map[string]Note{}, Gates: map[string]Note{}, Waves: map[string]Note{}, Evidence: map[string][]Note{}, Attempts: map[string][]Note{}}
	for _, task := range snap.tasks {
		idx.Tasks[stringField(task.Data, "id")] = task
	}
	for _, gate := range snap.gates {
		idx.Gates[stringField(gate.Data, "id")] = gate
	}
	for _, evidence := range snap.evidence {
		taskID := stringField(evidence.Data, "task")
		idx.Evidence[taskID] = append(idx.Evidence[taskID], evidence)
	}
	for _, attempt := range snap.attemptNotes {
		taskID := stringField(attempt.Data, "task")
		idx.Attempts[taskID] = append(idx.Attempts[taskID], attempt)
	}
	for _, item := range snap.waves {
		idx.Waves[stringField(item.Data, "id")] = item
	}
	return withV7Archive(idx, snap.project.VaultRoot)
}

func serveRunsByTask(runs []RunStatus) map[string]RunStatus {
	out := map[string]RunStatus{}
	for _, run := range runs {
		out[firstNonEmpty(run.ItemID, run.RecordID)] = run
	}
	return out
}

// serveWaitingMembers splits wave members into capacity holders and waiters.
// Done, review, cancelled, closed, and superseded members wait on nothing.
func serveWaitingMembers(snap serveSnapshot, wave Note, runs map[string]RunStatus) (owners, waiting []string) {
	for _, id := range normalizeList(wave.Data["members"]) {
		task, ok := snap.notesByID[id]
		if !ok || serveNoteKind(task) != "task" {
			continue
		}
		if run, ok := runs[id]; ok && runConsumesDispatchCapacity(run) {
			owners = append(owners, id)
			continue
		}
		status := strings.ToLower(strings.TrimSpace(stringField(task.Data, "status")))
		switch status {
		case "done", "closed", "review", "cancelled", "superseded":
		default:
			waiting = append(waiting, id)
		}
	}
	sort.Strings(owners)
	sort.Strings(waiting)
	return owners, waiting
}

func serveWaveAuthorizationState(snap serveSnapshot, idx v7Index, wave Note, context *waveMaterialReadContext) (state, action string) {
	projection := serveCachedWaveAuthorization(snap, idx, wave, context)
	return fallback(stringField(projection, "state"), "disarmed"), stringField(projection, "action")
}

// recoveryForWave renders the shared diagnosis for one wave. Precedence is
// deliberate: project-off, authorization, daemon availability, capacity
// owners, dependency waits, then the normal queued wait. Queued work is
// reported as queued, never as running.
func (s *serveServer) recoveryForWave(wave Note, snap serveSnapshot, idx v7Index, runs map[string]RunStatus, rctx serveRecoveryContext) *serveRecovery {
	waveID := stringField(wave.Data, "id")
	authState, authAction := serveWaveAuthorizationState(snap, idx, wave, rctx.material)
	recovery := &serveRecovery{
		Authorization: authState,
		Capabilities:  serveRecoveryCapabilitiesFor(),
	}
	for _, id := range normalizeList(wave.Data["members"]) {
		if task, ok := idx.Tasks[id]; ok {
			recovery.Escalations = append(recovery.Escalations, serveEscalationsForRecord(rctx.escalations, trackerRecordID(task))...)
		}
	}
	if rctx.scheduleOK {
		schedule := rctx.schedule
		recovery.Schedule = &schedule
		recovery.Overdue = rctx.overdue
	}
	owners, waiting := serveWaitingMembers(snap, wave, runs)
	for _, id := range normalizeList(wave.Data["members"]) {
		task, ok := idx.Tasks[id]
		if !ok {
			continue
		}
		recordID := trackerRecordID(task)
		if _, ok := rctx.directives[recordID]; ok {
			recovery.Queued = true
			break
		}
		if run, ok := runs[id]; ok && !run.Terminal && strings.TrimSpace(run.LeaseState) == string(LeaseStateUnclaimed) {
			recovery.Queued = true
			break
		}
	}
	setCause := func(code, cause, actor, action string) {
		recovery.CauseCode, recovery.BlockingCause, recovery.NextActor, recovery.NextAction = code, cause, actor, action
	}
	switch {
	case !snap.project.Enabled:
		setCause("project_disabled", "Background work is off for this project.", string(DiagnosticAuthorityOperator), "tusker projects set "+snap.projectID+" --on")
	case authState == "stale":
		setCause("stale", "Wave authorization is stale.", string(DiagnosticAuthorityOperator), firstNonEmpty(authAction, "tusker start "+waveID))
	case authState == "paused":
		setCause("paused", "Wave is paused.", string(DiagnosticAuthorityOperator), firstNonEmpty(authAction, "tusker start "+waveID))
	case authState == "disarmed":
		setCause("disarmed", "Wave authorization is disarmed.", string(DiagnosticAuthorityOperator), firstNonEmpty(authAction, "tusker start "+waveID))
	case len(waiting) > 0 && rctx.daemonAbsent:
		setCause("doctor-daemon-absent", "Work waits on daemon reconciliation but no daemon poll was recorded.", string(DiagnosticAuthorityOperator), "start the resident daemon or enable Background work")
	case len(waiting) > 0 && rctx.daemonStale:
		setCause("doctor-daemon-stale", "Work waits on daemon reconciliation but the last recorded poll was "+rctx.lastPoll+".", string(DiagnosticAuthorityOperator), "restore daemon reconciliation so queued work advances")
	case len(waiting) > 0 && len(owners) > 0:
		setCause("doctor-project-capacity", fmt.Sprintf("%d active run(s) hold execution capacity: %s.", len(owners), strings.Join(owners, ", ")), string(DiagnosticAuthorityDaemon), "wait for running work or raise capacity in Settings")
	default:
		for _, id := range waiting {
			if explanation, ok := snap.queue[id]; ok && len(explanation.Blockers) > 0 {
				setCause("dependency_waiting", explanation.Blockers[0], string(DiagnosticAuthorityAgent), "")
				break
			}
		}
		if recovery.CauseCode == "" && len(waiting) > 0 {
			nextCheck := ""
			if rctx.scheduleOK && strings.TrimSpace(rctx.schedule.NextDueAt) != "" {
				nextCheck = " Next check " + rctx.schedule.NextDueAt + "."
			}
			setCause("queued", "Queued."+nextCheck, string(DiagnosticAuthorityDaemon), "")
		}
	}
	if recovery.CauseCode == "" && rctx.overdue && len(waiting) > 0 {
		setCause("reconcile-overdue", rctx.overdueCause, string(DiagnosticAuthorityOperator), "trigger a daemon poll for this project")
	}
	return recovery
}

// recoveryForTask renders the shared diagnosis for one task, reusing the
// wave cause, gate state, directive state, and run state with the same codes
// the doctor reports.
func (s *serveServer) recoveryForTask(task Note, snap serveSnapshot, idx v7Index, runs map[string]RunStatus, waveAuth map[string]string, rctx serveRecoveryContext) *serveRecovery {
	taskID := stringField(task.Data, "id")
	recovery := &serveRecovery{
		Authorization: fallback(waveAuth[stringField(task.Data, "wave")], "disarmed"),
		Capabilities:  serveRecoveryCapabilitiesFor(),
		Escalations:   serveEscalationsForRecord(rctx.escalations, trackerRecordID(task)),
	}
	if rctx.scheduleOK {
		schedule := rctx.schedule
		recovery.Schedule = &schedule
		recovery.Overdue = rctx.overdue
	}
	setCause := func(code, cause, actor, action string) {
		recovery.CauseCode, recovery.BlockingCause, recovery.NextActor, recovery.NextAction = code, cause, actor, action
	}
	run, hasRun := runs[taskID]
	active := hasRun && runConsumesDispatchCapacity(run)
	_, hasDirective := rctx.directives[trackerRecordID(task)]
	waiting := !active
	if hasRun {
		switch strings.ToLower(strings.TrimSpace(stringField(task.Data, "status"))) {
		case "done", "closed", "cancelled", "superseded":
			waiting = false
		}
	}
	recovery.Queued = hasDirective || (waiting && hasRun && !run.Terminal && strings.TrimSpace(run.LeaseState) == string(LeaseStateUnclaimed))
	switch {
	case !snap.project.Enabled:
		setCause("project_disabled", "Background work is off for this project.", string(DiagnosticAuthorityOperator), "tusker projects set "+snap.projectID+" --on")
	case !waiting:
	case recovery.Authorization == "paused":
		setCause("paused", "Wave is paused.", string(DiagnosticAuthorityOperator), "tusker start "+stringField(task.Data, "wave"))
	case recovery.Authorization == "stale" || recovery.Authorization == "disarmed":
		setCause(recovery.Authorization, "Wave authorization is "+recovery.Authorization+".", string(DiagnosticAuthorityOperator), "tusker start "+stringField(task.Data, "wave"))
	default:
		if gates := serveOpenHumanGatesForTask(snap, taskID); len(gates) > 0 {
			gate := gates[0]
			setCause("HUMAN_GATE_OPEN", firstNonEmpty(gate.Reason, "Waiting on a human gate: "+gate.Title), string(DiagnosticAuthorityHuman), firstNonEmpty(gate.Action, ""))
			break
		}
		if explanation, ok := snap.queue[taskID]; ok && len(explanation.Blockers) > 0 {
			setCause("dependency_waiting", explanation.Blockers[0], string(DiagnosticAuthorityAgent), "")
			break
		}
		if waiting && rctx.daemonAbsent {
			setCause("doctor-daemon-absent", "Work waits on daemon reconciliation but no daemon poll was recorded.", string(DiagnosticAuthorityOperator), "start the resident daemon or enable Background work")
			break
		}
		if waiting && rctx.daemonStale {
			setCause("doctor-daemon-stale", "Work waits on daemon reconciliation but the last recorded poll was "+rctx.lastPoll+".", string(DiagnosticAuthorityOperator), "restore daemon reconciliation so queued work advances")
			break
		}
		if waiting && hasDirective {
			nextCheck := ""
			if rctx.scheduleOK && strings.TrimSpace(rctx.schedule.NextDueAt) != "" {
				nextCheck = " Next check " + rctx.schedule.NextDueAt + "."
			}
			setCause("queued", "Queued."+nextCheck, string(DiagnosticAuthorityDaemon), "")
		}
	}
	if recovery.CauseCode == "" && rctx.overdue && waiting {
		setCause("reconcile-overdue", rctx.overdueCause, string(DiagnosticAuthorityOperator), "trigger a daemon poll for this project")
	}
	return recovery
}

// attachRecoveryInputs builds the shared inputs for one response attachment
// pass: the note index, the runs by task, and the recovery context.
func (s *serveServer) attachRecoveryInputs(snap serveSnapshot, contexts ...*waveMaterialReadContext) (v7Index, map[string]RunStatus, serveRecoveryContext) {
	now := time.Now().UTC()
	idx := serveSnapshotIndex(snap)
	rctx := s.newServeRecoveryContext(snap.projectID, now)
	rctx.material = sharedWaveMaterialReadContext(contexts)
	for id, directive := range rctx.directives {
		if directive.WaveID == "" {
			continue
		}
		wave, ok := idx.Waves[directive.WaveID]
		if !ok {
			delete(rctx.directives, id)
			continue
		}
		auth := serveCachedWaveAuthorization(snap, idx, wave, rctx.material)
		if directive.AuthorizationFingerprint != stringField(auth, "authorizedFingerprint") || directive.WaveAuthorizedAt != stringField(auth, "at") {
			delete(rctx.directives, id)
		}
	}
	return idx, serveRunsByTask(snap.runs), rctx
}

func (s *serveServer) attachWaveRecovery(out []serveWaveSummary, snap serveSnapshot, contexts ...*waveMaterialReadContext) []serveWaveSummary {
	idx, runs, rctx := s.attachRecoveryInputs(snap, contexts...)
	for i := range out {
		if wave, ok := snap.notesByID[out[i].ID]; ok {
			out[i].Recovery = s.recoveryForWave(wave, snap, idx, runs, rctx)
		}
	}
	return out
}

func (s *serveServer) attachWaveListRecovery(out []serveWaveListItem, snap serveSnapshot, contexts ...*waveMaterialReadContext) []serveWaveListItem {
	idx, runs, rctx := s.attachRecoveryInputs(snap, contexts...)
	for i := range out {
		if wave, ok := snap.notesByID[out[i].ID]; ok {
			out[i].Recovery = s.recoveryForWave(wave, snap, idx, runs, rctx)
		}
	}
	return out
}

func (s *serveServer) attachTaskRecovery(out []serveTaskCapsule, snap serveSnapshot) []serveTaskCapsule {
	idx, runs, rctx := s.attachRecoveryInputs(snap)
	waveAuth := map[string]string{}
	for _, wave := range snap.waves {
		state, _ := serveWaveAuthorizationState(snap, idx, wave, rctx.material)
		waveAuth[stringField(wave.Data, "id")] = state
	}
	for i := range out {
		if task, ok := snap.notesByID[out[i].ID]; ok {
			out[i].Recovery = s.recoveryForTask(task, snap, idx, runs, waveAuth, rctx)
		}
	}
	return out
}

func serveWaveTaskGroup(snap serveSnapshot, task Note) string {
	status := serveTaskStatus(snap, task)
	switch status {
	case "done", "review":
		return status
	case "in_progress":
		return "running"
	case "blocked":
		return "blocked"
	}
	rawStatus := strings.ToLower(strings.TrimSpace(stringField(task.Data, "status")))
	readiness := strings.ToLower(strings.TrimSpace(stringField(task.Data, "readiness")))
	if rawStatus == "cancelled" || rawStatus == "superseded" || readiness == "held" {
		return "parked"
	}
	if strings.HasPrefix(readiness, "blocked") || strings.HasPrefix(readiness, "waiting_on") {
		return "blocked"
	}
	return "ready"
}

func serveEmptyStatusCounts() map[string]int {
	return map[string]int{"backlog": 0, "ready": 0, "in_progress": 0, "running": 0, "review": 0, "blocked": 0, "parked": 0, "done": 0}
}

func serveTaskCapsuleFor(snap serveSnapshot, task Note) serveTaskCapsule {
	id := stringField(task.Data, "id")
	epicID := stringField(task.Data, "epic")
	waveID := stringField(task.Data, "wave")
	explanation := snap.queue[id]
	openGates := serveOpenHumanGatesForTask(snap, id)
	touched, touchedOK := taskLastTouched(task.Data)
	return serveTaskCapsule{
		Lifecycle:       taskLifecycle(task.Data, time.Now().UTC(), loadLifecycleConfig(snap.project.VaultRoot)),
		LastTouched:     formatTouched(touched, touchedOK),
		ParkReason:      stringField(task.Data, "park_reason"),
		ID:              id,
		Title:           stringField(task.Data, "title"),
		WaveID:          waveID,
		WaveTitle:       serveWaveTitle(snap, waveID),
		WaveTerminal:    serveTaskWaveTerminal(snap, task),
		EpicID:          epicID,
		EpicTitle:       serveEpicTitle(snap, epicID),
		Status:          serveTaskStatus(snap, task),
		Readiness:       serveReadiness(task),
		Priority:        strings.ToLower(firstNonEmpty(stringField(task.Data, "priority"), "p2")),
		Risk:            strings.ToLower(firstNonEmpty(stringField(task.Data, "risk"), "medium")),
		HasGate:         len(openGates) > 0,
		OpenGates:       openGates,
		UpdatedAt:       serveUpdatedAt(task),
		ProjectID:       snap.projectID,
		RawStatus:       stringField(task.Data, "status"),
		RawReadiness:    stringField(task.Data, "readiness"),
		ReworkCount:     serveReworkCount(task),
		Blockers:        append([]string{}, explanation.Blockers...),
		Dispatchable:    explanation.Dispatchable,
		NextOwner:       stringField(task.Data, "next_owner"),
		NextAction:      stringField(task.Data, "next_action"),
		WorkRevision:    intField(task.Data, "work_revision"),
		ReadinessSource: "automation_queue",
		State:           serveTaskStateFor(snap, task),
	}
}

// serveTaskWaveTerminal follows the canonical wave membership first, then the
// legacy task field, so a stale task projection cannot make a landed wave
// selectable for landing again.
func serveTaskWaveTerminal(snap serveSnapshot, task Note) bool {
	taskID := strings.TrimSpace(stringField(task.Data, "id"))
	waveID := strings.TrimSpace(stringField(task.Data, "wave"))
	for _, wave := range snap.waves {
		candidateID := strings.TrimSpace(stringField(wave.Data, "id"))
		if candidateID == "" || !containsString(normalizeList(wave.Data["members"]), taskID) {
			continue
		}
		waveID = candidateID
		break
	}
	if waveID == "" {
		return false
	}
	for _, wave := range snap.waves {
		if strings.TrimSpace(stringField(wave.Data, "id")) == waveID {
			return !serveReviewWaveCandidate(wave)
		}
	}
	return false
}

func serveTaskStatus(snap serveSnapshot, task Note) string {
	id := stringField(task.Data, "id")
	for _, run := range snap.runs {
		if (run.ItemID == id || run.RecordID == id) && isDispatchingLeaseState(run.LeaseState) {
			return "in_progress"
		}
	}
	rawStatus := strings.ToLower(stringField(task.Data, "status"))
	// Human-owned work that has reached its gate is review work even when the
	// canonical task row still says backlog. The raw status remains exposed for
	// traceability; this is the operator-facing lifecycle projection.
	if rawStatus != "rework" && serveHumanActionForTask(snap, task) != nil {
		return "review"
	}
	switch rawStatus {
	case "done", "closed":
		return "done"
	case "review":
		return "review"
	case "blocked":
		return "blocked"
	case "ready", "rework":
		return "ready"
	case "backlog", "draft":
		return "backlog"
	default:
		return "backlog"
	}
}

func serveReadiness(task Note) string {
	if strings.EqualFold(stringField(task.Data, "status"), "rework") {
		return "ready"
	}
	raw := strings.ToLower(firstNonEmpty(stringField(task.Data, "readiness"), stringField(task.Data, "status")))
	switch {
	case raw == "waiting_on_human":
		return "waiting_on_human"
	case raw == "waiting_on_review":
		return "waiting_on_review"
	case strings.Contains(raw, "dep"):
		return "blocked_dependency"
	case strings.Contains(raw, "gate"), strings.Contains(raw, "human"), strings.Contains(raw, "review"):
		return "blocked_gate"
	case strings.Contains(raw, "draft"):
		return "draft"
	default:
		return "ready"
	}
}

func serveEpicTitle(snap serveSnapshot, epicID string) string {
	if epic, ok := snap.notesByID[epicID]; ok {
		return firstNonEmpty(stringField(epic.Data, "title"), epicID)
	}
	return epicID
}

func serveWaveTitle(snap serveSnapshot, waveID string) string {
	if waveID == "" {
		return ""
	}
	if wave, ok := snap.notesByID[waveID]; ok {
		return firstNonEmpty(stringField(wave.Data, "title"), waveID)
	}
	return waveID
}

func serveUpdatedAt(note Note) string {
	if v := firstNonEmpty(stringField(note.Data, "updated_at"), stringField(note.Data, "updated"), stringField(note.Data, "created_at"), stringField(note.Data, "created")); v != "" {
		return v
	}
	if info, err := os.Stat(note.AbsolutePath); err == nil {
		return info.ModTime().UTC().Format(time.RFC3339)
	}
	return ""
}

func serveAcceptanceRows(task Note) []serveAcceptanceRow {
	proofs := serveAcceptanceProofs(task)
	content := sectionContent(task.Body, "## Acceptance")
	out := []serveAcceptanceRow{}
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "|") {
			continue
		}
		cells := v7MarkdownTableCells(trimmed)
		if len(cells) < 2 || strings.EqualFold(cells[0], "id") || strings.Trim(cells[0], "-: ") == "" {
			continue
		}
		id := normalizeV7AcceptanceID(cells[0])
		if id == "" {
			continue
		}
		out = append(out, serveAcceptanceRow{ID: id, Text: cells[1], Proof: firstNonEmpty(proofs[id], "pending")})
	}
	return out
}

// serveAcceptanceRowsMarkingStale shows a review task's passing criterion as
// "stale" when its command proof no longer matches the work; accepting the
// task reruns that check.
func serveAcceptanceRowsMarkingStale(vaultPath string, task Note) []serveAcceptanceRow {
	rows := serveAcceptanceRows(task)
	if !strings.EqualFold(stringField(task.Data, "status"), "review") {
		return rows
	}
	ids := v7AcceptanceIDs(task.Body)
	stale := map[string]bool{}
	for _, row := range parseV7VerificationRows(v7TaskWithStaleCommandRowsPending(vaultPath, task).Body) {
		if strings.EqualFold(strings.TrimSpace(row.Result), "pending") {
			for _, id := range v7CoverTextToAcceptanceIDs(row.CoverText, ids) {
				stale[id] = true
			}
		}
	}
	for i := range rows {
		if rows[i].Proof == "pass" && stale[rows[i].ID] {
			rows[i].Proof = "stale"
		}
	}
	return rows
}

func serveAcceptanceProofs(task Note) map[string]string {
	ids := v7AcceptanceIDs(task.Body)
	proofs := map[string]string{}
	for _, id := range ids {
		proofs[id] = "pending"
	}
	for _, row := range parseV7VerificationRows(task.Body) {
		result := serveProofResult(row.Result)
		for _, id := range v7CoverTextToAcceptanceIDs(row.CoverText, ids) {
			if result == "fail" || proofs[id] != "pass" {
				proofs[id] = result
			}
		}
	}
	return proofs
}

func serveProofResult(result string) string {
	switch strings.ToLower(strings.TrimSpace(result)) {
	case "pass":
		return "pass"
	case "fail", "blocked":
		return "fail"
	default:
		return "pending"
	}
}

func serveVerificationRows(task Note) []serveVerificationRow {
	out := []serveVerificationRow{}
	for _, row := range parseV7VerificationRows(task.Body) {
		out = append(out, serveVerificationRow{
			ID:      row.CoverText,
			Command: row.Check,
			Result:  serveProofResult(row.Result),
			Detail:  row.Notes,
		})
	}
	return out
}

func serveEvidenceCards(snap serveSnapshot, task Note) []serveEvidenceCard {
	taskID := stringField(task.Data, "id")
	out := []serveEvidenceCard{}
	for _, evidence := range snap.evidence {
		if !serveEvidenceCoversTask(evidence, taskID) {
			continue
		}
		id := stringField(evidence.Data, "id")
		refs := normalizeList(evidence.Data["artifact_paths"])
		ref := firstNonEmpty(stringField(evidence.Data, "artifact"), evidence.RelativePath)
		if len(refs) > 0 {
			ref = refs[0]
		}
		availability, href := "available", ""
		expiredAt := stringField(task.Data, "artifacts_expired_at")
		if stringField(task.Data, "artifacts_availability") == "expired" {
			availability = "expired"
		} else if strings.HasPrefix(ref, "external:") {
			href = strings.TrimPrefix(ref, "external:")
		} else if full, ok := safeRepoPath(v7RepoRoot(snap.project.VaultRoot), strings.TrimPrefix(ref, "link-only:")); ok && fileExists(full) {
			href = docDeepLink(stringField(task.Data, "project"), strings.TrimPrefix(ref, "link-only:"))
		} else if len(refs) > 0 {
			availability = "missing"
		}
		out = append(out, serveEvidenceCard{
			ID:    id,
			Label: firstNonEmpty(stringField(evidence.Data, "title"), id),
			Kind:  firstNonEmpty(stringField(evidence.Data, "evidence_kind"), "file"),
			Ref:   ref, Href: href, Availability: availability, ExpiredAt: expiredAt, Kept: boolField(task.Data, "artifacts_keep"),
		})
	}
	return out
}

func serveEvidenceCoversTask(evidence Note, taskID string) bool {
	for _, cover := range normalizeList(evidence.Data["covers"]) {
		if strings.HasPrefix(wikiTarget(cover), taskID) {
			return true
		}
	}
	return false
}

func serveTaskDeps(snap serveSnapshot, task Note) []serveTaskDependency {
	out := []serveTaskDependency{}
	for _, dep := range serveTaskDepIDs(task) {
		if note, ok := snap.notesByID[dep]; ok {
			out = append(out, serveTaskDependency{ID: dep, Title: stringField(note.Data, "title"), Status: serveTaskStatus(snap, note)})
		} else {
			out = append(out, serveTaskDependency{ID: dep, Title: dep, Status: "backlog"})
		}
	}
	return out
}

func serveTaskDepIDs(task Note) []string {
	var deps []string
	for _, key := range []string{"dependencies", "deps", "blocked_by"} {
		for _, dep := range normalizeList(task.Data[key]) {
			dep = parseV7DependencyEdge(dep).ID
			if dep != "" {
				deps = append(deps, dep)
			}
		}
	}
	return uniqueStrings(deps)
}

func serveGatesForTask(snap serveSnapshot, taskID string) []serveGate {
	out := []serveGate{}
	for _, gate := range snap.gates {
		if !serveGateBlocksTask(gate, taskID) {
			continue
		}
		out = append(out, serveGateFromNote(gate))
	}
	return out
}

func serveUnsatisfiedGatesForTask(snap serveSnapshot, taskID string) []serveGate {
	out := []serveGate{}
	for _, gate := range serveGatesForTask(snap, taskID) {
		if !gate.Satisfied && strings.EqualFold(gateStatusForServe(snap, gate.ID), "open") {
			out = append(out, gate)
		}
	}
	return out
}

func serveOpenHumanGatesForTask(snap serveSnapshot, taskID string) []serveGateDetail {
	out := []serveGateDetail{}
	for _, gate := range snap.gates {
		if !strings.EqualFold(stringField(gate.Data, "status"), "open") ||
			!serveHumanOwner(stringField(gate.Data, "owner")) ||
			!serveGateBlocksTask(gate, taskID) {
			continue
		}
		detail := serveGateDetailFromNote(gate)
		detail.Body = ""
		out = append(out, detail)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func gateStatusForServe(snap serveSnapshot, gateID string) string {
	for _, gate := range snap.gates {
		if stringField(gate.Data, "id") == gateID {
			return stringField(gate.Data, "status")
		}
	}
	return ""
}

func serveGateBlocksTask(gate Note, taskID string) bool {
	for _, block := range normalizeList(gate.Data["blocks"]) {
		if strings.EqualFold(wikiTarget(block), taskID) {
			return true
		}
	}
	for _, cover := range normalizeList(gate.Data["covers"]) {
		cover = strings.ToUpper(strings.TrimSpace(cover))
		if strings.HasPrefix(cover, strings.ToUpper(taskID)+":") {
			return true
		}
	}
	return false
}

func serveGateBlockIDs(gate Note) []string {
	blocks := make([]string, 0)
	for _, block := range normalizeList(gate.Data["blocks"]) {
		if id := wikiTarget(block); id != "" {
			blocks = append(blocks, id)
		}
	}
	return uniqueStrings(blocks)
}

func serveGateBlockedTaskIDs(snap serveSnapshot, gateID string) []string {
	var gateNote Note
	for _, gate := range snap.gates {
		if stringField(gate.Data, "id") == gateID {
			gateNote = gate
			break
		}
	}
	if len(gateNote.Data) == 0 {
		return []string{}
	}
	ids := make([]string, 0)
	for _, task := range snap.tasks {
		id := stringField(task.Data, "id")
		if id != "" && serveGateBlocksTask(gateNote, id) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return uniqueStrings(ids)
}

func serveGateFromNote(gate Note) serveGate {
	rawKind := firstNonEmpty(stringField(gate.Data, "gate_kind"), stringField(gate.Data, "kind"))
	kind := serveGateKind(rawKind)
	out := serveGate{
		ID:        stringField(gate.Data, "id"),
		Kind:      kind,
		Owner:     stringField(gate.Data, "owner"),
		Satisfied: serveGateSatisfied(gate),
		RawKind:   rawKind,
		Question:  nil,
		Ask:       nil,
		Path:      nil,
		SpecTitle: nil,
		SpecPath:  nil,
	}
	action := firstNonEmpty(stringField(gate.Data, "action"), sectionContent(gate.Body, "## Action"), stringField(gate.Data, "title"))
	switch kind {
	case "clarify":
		out.Question = firstNonEmpty(stringField(gate.Data, "question"), action)
	case "provision":
		out.Ask = firstNonEmpty(stringField(gate.Data, "ask"), action)
		out.Path = nullIfBlank(firstNonEmpty(stringField(gate.Data, "path"), stringField(gate.Data, "material_path")))
	case "approve-spec":
		out.SpecTitle = firstNonEmpty(stringField(gate.Data, "spec_title"), stringField(gate.Data, "title"))
		out.SpecPath = nullIfBlank(firstNonEmpty(stringField(gate.Data, "spec_path"), serveFirstMarkdownPath(action)))
	}
	return out
}

func serveGateKind(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(raw, "provision"), raw == "auth", raw == "env":
		return "provision"
	case strings.Contains(raw, "approve"), strings.Contains(raw, "signoff"), strings.Contains(raw, "sign-off"), strings.Contains(raw, "spec"):
		return "approve-spec"
	case raw == "review":
		return "review"
	case raw == "failed":
		return "failed"
	default:
		return "clarify"
	}
}

func serveGateSatisfied(gate Note) bool {
	status := strings.ToLower(stringField(gate.Data, "status"))
	return status == "satisfied" || status == "closed" || status == "waived" || status == "obsolete" || stringField(gate.Data, "satisfied_at") != ""
}

func serveFirstMarkdownPath(text string) string {
	for _, field := range strings.Fields(text) {
		cleaned := strings.Trim(field, "`'\"()[],:;")
		if strings.HasSuffix(cleaned, ".md") {
			return cleaned
		}
	}
	return ""
}

func serveBullets(text string) []string {
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimPrefix(trimmed, "- ")
		trimmed = strings.TrimSpace(trimmed)
		if trimmed != "" && trimmed != "TBD." {
			out = append(out, trimmed)
		}
	}
	return out
}

func nullIfBlank(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func printServeHelp() {
	fmt.Println(`Usage:
  tusker serve [--addr 127.0.0.1:7420] [--vault <path>] --by human:<name>

Purpose:
  Serve the embedded Tusker operator control room and JSON API over the
  repo-local vault plus daemon runtime store. The server is localhost-only.

Endpoints:
  GET /api/daemon
  POST /api/daemon/(start|stop|resume|limits)
  GET /api/projects
  POST /api/projects/<id>/(settings|automation|remove)
  GET /api/config?project=<id>&key=<key>
  POST /api/setup/(doctor|repair)
  GET /api/needs?project=<id>
  GET /api/summary?project=<id>
  GET /api/morning-brief?project=<id>[&date=YYYY-MM-DD]
  GET /api/runs?project=<id>
  GET /api/runs/<task-id>
  GET /api/executions?project=<id>[&root=&parent=&task=&wave=&provider=&provider_id=&agent_type=&name=&cursor=&limit=]
  GET /api/executions/inbox?project=<id>
  POST /api/runs/<task-id>/redrive
  GET /api/epics?project=<id>
  GET /api/waves?project=<id>
  GET /api/waves/<wave-id>
  POST /api/waves/<wave-id>/land
  GET /api/tasks?project=<id>
  GET /api/tasks/<task-id>
  GET /api/archived?project=<id>
  POST /api/tasks/<task-id>/(route|status|discard|close|land)
  GET /api/gates[?task=<id>]
  POST /api/gates/<gate-id>/(satisfy|waive|obsolete)
  GET /api/evidence[?task=<id>]
  POST /api/evidence
  GET /api/decisions[?epic=<id>]
  GET /api/feedback
  POST /api/feedback
  GET /api/attempts[?task=<id>]
  GET /api/docs?project=<id>
  GET /api/docs/<repo-path>`)
}

// handleArchived lists the project's archived tasks and waves (read-only
// history moved to .tusker/archive by `tusker archive`).
func (s *serveServer) handleArchived(w http.ResponseWriter, r *http.Request) {
	snap, err := s.loadSnapshotForRequest(r)
	if err != nil {
		serveJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	items := []map[string]any{}
	if notes, err := listArchivedNotes(snap.project.VaultRoot); err == nil {
		for _, note := range notes {
			id := stringField(note.Data, "id")
			closed, ok := taskClosedAt(note.Data)
			items = append(items, map[string]any{
				"id": id, "kind": effectiveV7Kind(note.Data), "title": stringField(note.Data, "title"),
				"status": stringField(note.Data, "status"), "epicId": firstNonEmpty(wikiTarget(note.Data["epic"]), v7EpicFromTaskID(id)),
				"waveId": stringField(note.Data, "wave"), "closedAt": formatTouched(closed, ok), "path": note.RelativePath,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool { return toString(items[i]["id"]) < toString(items[j]["id"]) })
	serveJSON(w, http.StatusOK, map[string]any{"count": len(items), "items": items})
}
