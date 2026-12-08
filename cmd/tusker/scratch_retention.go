package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const defaultScratchTTLDays = 7

const defaultScratchBudgetBytes int64 = 200 << 20 // 200 MiB

const scratchRetentionLockTimeout = 10 * time.Second

// maxScratchTTLDays stays below the point where days overflow an int64
// nanosecond time.Duration (~106751 days); past it the cutoff would wrap into
// the future and select every entry for deletion.
const maxScratchTTLDays = 100000

var (
	// errNotTuskerVault means the path is not provably a Tusker vault, so no
	// deletion is authorized there. Callers treat it as "nothing to do".
	errNotTuskerVault = errors.New("not a Tusker vault")
	// errScratchRootUnsafe means scratch exists but is not a real directory
	// (most importantly, it is a symlink that would redirect deletion).
	errScratchRootUnsafe = errors.New("scratch root is not a real directory")
	// errNotScratchChild means a deletion target is not a single direct child
	// of the scratch root.
	errNotScratchChild = errors.New("target is not a direct child of scratch")
)

// scratchEntry is one top-level entry under <vault>/scratch.
type scratchEntry struct {
	Name   string    // entry name, e.g. "SGC-T-0001" or "orig-piano"
	Path   string    // absolute path
	Bytes  int64     // logical size beneath it (or its own size if a file)
	Newest time.Time // newest mtime found beneath it
	Dir    bool      // entry is a real directory (false: loose file or symlink)
	Reason string    // why the plan reclaims it; empty outside a plan
}

// Reclaim reasons, in the order the dry run reports them.
const (
	scratchReasonClosedTask = "closed task"
	scratchReasonHandNamed  = "hand-named idle"
	scratchReasonLooseFile  = "loose file"
)

// scratchLooseFileIdle is how long a loose file at the scratch root may sit
// idle before gc takes it (capped by a shorter --ttl).
const scratchLooseFileIdle = 24 * time.Hour

// scratchGCOutcome reports what an apply actually did, including partial
// progress when it stops early. Bytes are logical FileInfo sizes, not measured
// freed blocks: hardlinks, sparse files, and open descriptors all make the two
// differ.
type scratchGCOutcome struct {
	Deleted   []scratchEntry
	Skipped   []scratchEntry // changed after planning; deliberately left alone
	Reclaimed int64
	Failed    string // entry path that errored, if any
}

// scratchRootPath is the unvalidated display path. Never delete based on it;
// use resolveScratchRoot instead.
func scratchRootPath(vaultPath string) string {
	vaultPath = strings.TrimSpace(vaultPath)
	if vaultPath == "" {
		return ""
	}
	return filepath.Join(vaultPath, "scratch")
}

// reclaimLegacyDoubleTuskerPath relocates state that older builds wrote to
// vaultPath/.tusker/<rel> back to vaultPath/<rel>. vaultPath already IS the
// .tusker directory, so those joins produced a stray .tusker/.tusker/ tree.
// Best effort: anything already present at the canonical path wins, and errors
// are ignored because this is a compat sweep, not the caller's real work.
// ponytail: file-by-file merge; fine for locks and a handful of stranded
// attachments, not for a large tree.
func reclaimLegacyDoubleTuskerPath(vaultPath, rel string) {
	vaultPath = strings.TrimSpace(vaultPath)
	if vaultPath == "" || strings.TrimSpace(rel) == "" {
		return
	}
	legacy := filepath.Join(vaultPath, ".tusker", rel)
	canonical := filepath.Join(vaultPath, rel)
	info, err := os.Lstat(legacy)
	if err != nil {
		return
	}
	move := func(from, to string) {
		if _, err := os.Lstat(to); err == nil {
			return
		}
		if err := ensureDir(filepath.Dir(to)); err != nil {
			return
		}
		_ = os.Rename(from, to)
	}
	if !info.IsDir() {
		move(legacy, canonical)
		return
	}
	_ = filepath.WalkDir(legacy, func(p string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		sub, relErr := filepath.Rel(legacy, p)
		if relErr != nil {
			return nil
		}
		move(p, filepath.Join(canonical, sub))
		return nil
	})
}

// vaultAuthorizesDeletion is deliberately stricter than isVaultDir: a directory
// that merely contains work/ is not enough to authorize recursive deletion,
// because ordinary repositories have one.
func vaultAuthorizesDeletion(vaultPath string) bool {
	if !isV7VaultLayout(vaultPath) {
		return false
	}
	return fileExists(filepath.Join(vaultPath, "WORKFLOW.md")) ||
		fileExists(filepath.Join(vaultPath, "SKILL.md")) ||
		fileExists(filepath.Join(vaultPath, "config.yaml")) ||
		dirExists(filepath.Join(vaultPath, "_system"))
}

// resolveScratchRoot is the single authorization point for destroying anything
// under scratch. It fails closed: the vault must be provably a Tusker vault,
// and the scratch component itself must be a real directory. A symlinked vault
// root stays supported; only a symlinked scratch is refused, because following
// it would redirect deletion outside the vault.
func resolveScratchRoot(vaultPath string) (string, error) {
	vaultPath = strings.TrimSpace(vaultPath)
	if vaultPath == "" {
		return "", errNotTuskerVault
	}
	abs, err := filepath.Abs(vaultPath)
	if err != nil {
		return "", err
	}
	if !vaultAuthorizesDeletion(abs) {
		return "", errNotTuskerVault
	}
	root := filepath.Join(abs, "scratch")
	info, err := os.Lstat(root)
	if err != nil {
		if os.IsNotExist(err) {
			return root, nil // nothing there yet; callers handle an empty scan
		}
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errScratchRootUnsafe
	}
	return root, nil
}

// withScratchRetentionLock serializes Tusker-owned scratch writers with GC.
// The lock is outside scratch, rejects symlink redirects, and has a bounded
// wait so a stuck peer cannot hang an operator command forever.
func withScratchRetentionLock(vaultPath string, fn func() error) error {
	raw := strings.TrimSpace(vaultPath)
	if raw == "" {
		return errNotTuskerVault
	}
	root, err := filepath.Abs(raw)
	if err != nil {
		return errNotTuskerVault
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil || !vaultAuthorizesDeletion(root) {
		return errNotTuskerVault
	}
	lockDir := filepath.Join(root, "_system", "locks")
	for _, dir := range []string{filepath.Join(root, "_system"), lockDir} {
		if info, statErr := os.Lstat(dir); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return errScratchRootUnsafe
		}
	}
	if err := os.MkdirAll(lockDir, 0700); err != nil {
		return err
	}
	if info, statErr := os.Stat(lockDir); statErr != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errScratchRootUnsafe
	}
	lockPath := filepath.Join(lockDir, "scratch-retention.lock")
	if info, statErr := os.Lstat(lockPath); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return errScratchRootUnsafe
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, statErr := f.Stat(); statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() < 0 || !ownedSingleLink(info) {
		return errScratchRootUnsafe
	}
	deadline := time.Now().Add(scratchRetentionLockTimeout)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			return err
		}
		if time.Now().After(deadline) {
			return tuskerError("SCRATCH_RETENTION_LOCK_TIMEOUT", fmt.Sprintf("timed out waiting for scratch retention lock in %s", root))
		}
		time.Sleep(25 * time.Millisecond)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

func ownedSingleLink(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Getuid()) && st.Nlink == 1
}

func openSecureScratchAppendUnlocked(vaultPath, target string) (*os.File, error) {
	parentFD, base, inside, err := secureScratchParent(vaultPath, target)
	if err != nil {
		return nil, err
	}
	if !inside {
		return os.OpenFile(target, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW, 0600)
	}
	defer unix.Close(parentFD)
	fd, err := unix.Openat(parentFD, base, unix.O_CREAT|unix.O_APPEND|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != uint32(os.Getuid()) || st.Nlink != 1 || st.Mode&0077 != 0 {
		unix.Close(fd)
		return nil, errScratchRootUnsafe
	}
	return os.NewFile(uintptr(fd), target), nil
}

func secureScratchParent(vaultPath, target string) (int, string, bool, error) {
	vaultAbs, err := filepath.Abs(strings.TrimSpace(vaultPath))
	if err != nil {
		return -1, "", false, err
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return -1, "", false, err
	}
	vaultPhysical, err := filepath.EvalSymlinks(vaultAbs)
	if err != nil {
		return -1, "", false, err
	}
	for _, rootParts := range [][]string{{"scratch"}, {".tusker", "scratch"}} {
		root := filepath.Join(append([]string{vaultAbs}, rootParts...)...)
		rel, relErr := filepath.Rel(root, targetAbs)
		if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		fd, err := unix.Open(vaultPhysical, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return -1, "", true, err
		}
		parts := append(rootParts, strings.Split(rel, string(filepath.Separator))...)
		for _, part := range parts[:len(parts)-1] {
			var st unix.Stat_t
			err = unix.Fstatat(fd, part, &st, unix.AT_SYMLINK_NOFOLLOW)
			if errors.Is(err, unix.ENOENT) {
				err = unix.Mkdirat(fd, part, 0700)
			}
			if err != nil {
				unix.Close(fd)
				return -1, "", true, err
			}
			if err = unix.Fstatat(fd, part, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != uint32(os.Getuid()) || st.Mode&0022 != 0 {
				unix.Close(fd)
				return -1, "", true, errScratchRootUnsafe
			}
			next, openErr := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			unix.Close(fd)
			if openErr != nil {
				return -1, "", true, openErr
			}
			fd = next
		}
		return fd, parts[len(parts)-1], true, nil
	}
	return -1, "", false, nil
}

// removeScratchChild deletes exactly one direct child of a validated scratch
// root. It re-checks the root immediately before removing so a root swapped
// after resolveScratchRoot cannot redirect the delete.
func removeScratchChild(root, name string) error {
	name = strings.TrimSpace(name)
	if root == "" || name == "" || name == "." || name == ".." {
		return errNotScratchChild
	}
	if name != filepath.Base(name) || strings.ContainsRune(name, filepath.Separator) || strings.Contains(name, "/") {
		return errNotScratchChild
	}
	target := filepath.Join(root, name)
	rel, err := filepath.Rel(root, target)
	if err != nil || rel != name {
		return errNotScratchChild
	}
	rootFD, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	defer unix.Close(rootFD)
	return unlinkScratchEntryAt(rootFD, name)
}

func unlinkScratchEntryAt(parentFD int, name string) error {
	var st unix.Stat_t
	if err := unix.Fstatat(parentFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return unix.Unlinkat(parentFD, name, 0)
	}
	childFD, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(childFD), name)
	entries, readErr := f.ReadDir(-1)
	if readErr != nil {
		_ = f.Close()
		return readErr
	}
	for _, entry := range entries {
		if err := unlinkScratchEntryAt(childFD, entry.Name()); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return unix.Unlinkat(parentFD, name, unix.AT_REMOVEDIR)
}

// walkScratchEntry measures one top-level entry. Symlinks beneath the entry are
// not followed by WalkDir, so their targets are neither sized nor deleted.
func walkScratchEntry(root, name string) (scratchEntry, error) {
	entry := scratchEntry{Name: name, Path: filepath.Join(root, name)}
	err := filepath.WalkDir(entry.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if filepath.Clean(path) == entry.Path {
			entry.Dir = d.IsDir()
		}
		if !d.IsDir() {
			entry.Bytes += info.Size()
		}
		if info.ModTime().After(entry.Newest) {
			entry.Newest = info.ModTime()
		}
		return nil
	})
	return entry, err
}

// scanScratchEntries lists top-level entries under a validated scratch root.
// Returns an empty slice when scratch does not exist. A scan that cannot be
// completed is an error rather than a partial result: deleting from an
// incomplete scan would trade observability for risk.
func scanScratchEntries(vaultPath string) ([]scratchEntry, error) {
	root, err := resolveScratchRoot(vaultPath)
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return []scratchEntry{}, nil
		}
		return nil, err
	}
	entries := make([]scratchEntry, 0, len(items))
	for _, item := range items {
		entry, err := walkScratchEntry(root, item.Name())
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func totalScratchBytes(entries []scratchEntry) int64 {
	var total int64
	for _, entry := range entries {
		total += entry.Bytes
	}
	return total
}

// scratchIdleGrace keeps budget eviction away from entries that are still being
// written.
const scratchIdleGrace = time.Hour

// planScratchReclaim is the TTL sweep plus budget eviction. While scratch stays
// over budget it also takes idle scratch of released tasks, largest first.
// Open tasks are never taken. Entries that are not tasks go once idle past the
// TTL (folders) or a day (loose files). The returned cutoff is what
// applyScratchGC re-checks each task entry against.
func planScratchReclaim(vaultPath string, entries []scratchEntry, ttl time.Duration, budget int64, now time.Time) ([]scratchEntry, time.Time, error) {
	cutoff := now.Add(-ttl)
	if len(entries) == 0 {
		return nil, cutoff, nil
	}
	idx, err := loadV7Index(vaultPath)
	if err != nil {
		return nil, cutoff, err
	}
	plan := make([]scratchEntry, 0, len(entries))
	remaining := totalScratchBytes(entries)
	var candidates []scratchEntry
	idle := now.Add(-scratchIdleGrace)
	for _, entry := range entries {
		task, isTask := idx.Tasks[entry.Name]
		if !isTask {
			switch {
			case !entry.Dir && entry.Newest.Before(laterTime(cutoff, now.Add(-scratchLooseFileIdle))):
				entry.Reason = scratchReasonLooseFile
			case entry.Dir && entry.Newest.Before(cutoff):
				entry.Reason = scratchReasonHandNamed
			default:
				continue
			}
			plan = append(plan, entry)
			remaining -= entry.Bytes
			continue
		}
		entry.Reason = scratchReasonClosedTask
		if scratchTaskReleased(task, cutoff) {
			plan = append(plan, entry)
			remaining -= entry.Bytes
			continue
		}
		if scratchTaskReleased(task, idle) && entry.Newest.Before(idle) {
			candidates = append(candidates, entry)
		}
	}
	if remaining <= budget {
		return plan, cutoff, nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Bytes > candidates[j].Bytes
	})
	for _, entry := range candidates {
		if remaining <= budget {
			break
		}
		plan = append(plan, entry)
		remaining -= entry.Bytes
	}
	if idle.After(cutoff) {
		cutoff = idle
	}
	return plan, cutoff, nil
}

func laterTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// scratchTaskReleased reports whether a task's scratch may go: the task closed
// or was discarded at or before the given time, and nothing pins it.
func scratchTaskReleased(task Note, before time.Time) bool {
	if !v7TaskTerminal(task) {
		return false
	}
	terminal := firstNonEmpty(stringField(task.Data, "closed_at"), stringField(task.Data, "discarded_at"))
	stamp, err := time.Parse(time.RFC3339, terminal)
	return err == nil && !boolField(task.Data, "artifacts_keep") && !strings.HasPrefix(stringField(task.Data, "readiness"), "waiting_on_human") && !stamp.After(before)
}

// applyScratchGC removes planned entries, re-measuring each one immediately
// before deletion and skipping any that became active after planning. It stops
// at the first failure but still reports everything it completed.
func applyScratchGC(vaultPath string, entries []scratchEntry, cutoff time.Time) (scratchGCOutcome, error) {
	return applyScratchGCWithStore(nil, vaultPath, entries, cutoff)
}

// applyScratchGCWithStore checks live runs in store; nil opens the default
// state root. The daemon passes its own store so a non-default root is honored.
func applyScratchGCWithStore(store *RuntimeStore, vaultPath string, entries []scratchEntry, cutoff time.Time) (scratchGCOutcome, error) {
	var outcome scratchGCOutcome
	err := withScratchRetentionLock(vaultPath, func() error {
		var innerErr error
		outcome, innerErr = applyScratchGCUnlocked(store, vaultPath, entries, cutoff)
		return innerErr
	})
	return outcome, err
}

func applyScratchGCUnlocked(store *RuntimeStore, vaultPath string, entries []scratchEntry, cutoff time.Time) (scratchGCOutcome, error) {
	var outcome scratchGCOutcome
	root, err := resolveScratchRoot(vaultPath)
	if err != nil {
		return outcome, err
	}
	if store == nil {
		opened, openErr := OpenRuntimeStore(DefaultStateRoot())
		if openErr != nil {
			return outcome, openErr
		}
		defer opened.Close()
		store = opened
	}
	projectID, projectOK, projectErr := registeredProjectIDForVault(store, vaultPath)
	if projectErr != nil {
		return outcome, projectErr
	}
	idx, indexErr := loadV7Index(vaultPath)
	if indexErr != nil {
		return outcome, indexErr
	}
	for _, entry := range entries {
		current, err := walkScratchEntry(root, entry.Name)
		if err != nil {
			if os.IsNotExist(err) {
				continue // already gone; nothing to report
			}
			outcome.Failed = entry.Path
			return outcome, err
		}
		if current.Newest.After(entry.Newest) {
			// Written after planning: someone is using it.
			outcome.Skipped = append(outcome.Skipped, current)
			continue
		}
		// Only entries the plan classified are ours to delete; a name or old
		// mtime alone is not evidence. A name that is a task must be released.
		task, inIndex := idx.Tasks[entry.Name]
		if inIndex {
			if !scratchTaskReleased(task, cutoff) {
				outcome.Skipped = append(outcome.Skipped, current)
				continue
			}
		} else if entry.Reason != scratchReasonHandNamed && entry.Reason != scratchReasonLooseFile {
			outcome.Skipped = append(outcome.Skipped, current)
			continue
		}
		live, checkErr := scratchEntryHasLiveRunStore(store, projectID, projectOK, entry.Name)
		if checkErr != nil {
			outcome.Failed = entry.Path
			return outcome, checkErr
		}
		if live {
			outcome.Skipped = append(outcome.Skipped, current)
			continue
		}
		if err := removeScratchChild(root, entry.Name); err != nil {
			outcome.Failed = entry.Path
			return outcome, err
		}
		if inIndex {
			if err := recordScratchExpiry(vaultPath, entry.Name, time.Now().UTC()); err != nil {
				outcome.Failed = entry.Path
				return outcome, err
			}
		}
		current.Reason = entry.Reason
		outcome.Deleted = append(outcome.Deleted, current)
		outcome.Reclaimed += current.Bytes
	}
	return outcome, nil
}

func recordScratchExpiry(vaultPath, taskID string, at time.Time) error {
	idx, err := loadV7Index(vaultPath)
	if err != nil {
		return err
	}
	task, ok := idx.Tasks[taskID]
	if !ok {
		return tuskerError(errorNotFound, "V7 task not found: "+taskID)
	}
	data := cloneMap(task.Data)
	data["artifacts_availability"], data["artifacts_expired_at"] = "expired", at.Format(time.RFC3339)
	data["state_rev"] = v7StateRev(data, task.Body)
	_, err = saveV7DocumentCAS(task.AbsolutePath, data, task.Body, v7FrontmatterOrder["task"], stringField(task.Data, "state_rev"))
	return err
}

func scratchEntryHasLiveRunStore(store *RuntimeStore, projectID string, projectOK bool, name string) (bool, error) {
	if !projectOK {
		return false, nil
	}
	if !v7TaskIDPattern.MatchString(strings.TrimSpace(name)) {
		return false, nil
	}
	run, err := store.FindRunScoped(projectID, name)
	if err != nil || run == nil {
		return false, err
	}
	return runProcessGroupAlive(*run), nil
}
