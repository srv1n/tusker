package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const workMeasurementSnapshotLimit int64 = 512 << 20

// The original SQLite files are never opened by SQLite. WAL readers may write
// SHM even with mode=ro; only this bounded disposable copy may rebuild it.
func openWorkMeasurementSnapshot(root string) (*RuntimeStore, func(), error) {
	return openWorkMeasurementSnapshotWithLimit(root, workMeasurementSnapshotLimit, nil)
}

func measurementSnapshotFile(root, name string) (os.FileInfo, error) {
	info, err := os.Lstat(filepath.Join(root, name))
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0077 != 0 || !ok || st.Uid != uint32(os.Getuid()) || st.Nlink != 1 {
		return nil, fmt.Errorf("runtime_snapshot_unsafe_source: %s", name)
	}
	return info, nil
}

func measurementSnapshotSame(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

func openWorkMeasurementSnapshotWithLimit(root string, limit int64, afterCopy func()) (_ *RuntimeStore, cleanup func(), err error) {
	cleanup = func() {}
	if err = validateRuntimeStateRoot(root, true); err != nil {
		return nil, cleanup, err
	}
	names := []string{"daemon.db", "daemon.db-wal", "daemon.db-shm"}
	before := map[string]os.FileInfo{}
	var total int64
	for _, name := range names {
		info, e := measurementSnapshotFile(root, name)
		if errors.Is(e, os.ErrNotExist) && name != "daemon.db" {
			continue
		}
		if e != nil {
			return nil, cleanup, e
		}
		before[name] = info
		if name != "daemon.db-shm" {
			if info.Size() > limit-total {
				return nil, cleanup, fmt.Errorf("runtime_snapshot_byte_bound_reached")
			}
			total += info.Size()
		}
	}
	scratch, e := os.MkdirTemp("", "tusker-measurement-*")
	if e != nil {
		return nil, cleanup, e
	}
	cleanup = func() { _ = os.RemoveAll(scratch) }
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	// Root prevents parent/leaf path substitutions from escaping the validated
	// state directory. File identity is rechecked against the pre-copy inventory.
	source, e := os.OpenRoot(root)
	if e != nil {
		return nil, cleanup, e
	}
	defer source.Close()
	for _, name := range names[:2] {
		initial, exists := before[name]
		if !exists {
			continue
		}
		in, e := source.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if e != nil {
			return nil, cleanup, e
		}
		opened, e := in.Stat()
		if e != nil || !measurementSnapshotSame(initial, opened) {
			in.Close()
			return nil, cleanup, fmt.Errorf("runtime_snapshot_source_changed")
		}
		out, e := os.OpenFile(filepath.Join(scratch, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			in.Close()
			return nil, cleanup, e
		}
		n, copyErr := io.Copy(out, io.LimitReader(in, initial.Size()+1))
		final, statErr := in.Stat()
		in.Close()
		closeErr := out.Close()
		if copyErr != nil {
			return nil, cleanup, copyErr
		}
		if closeErr != nil {
			return nil, cleanup, closeErr
		}
		if statErr != nil || n != initial.Size() || !measurementSnapshotSame(initial, final) {
			return nil, cleanup, fmt.Errorf("runtime_snapshot_source_changed")
		}
	}
	if afterCopy != nil {
		afterCopy()
	}
	for _, name := range names {
		current, e := measurementSnapshotFile(root, name)
		initial, exists := before[name]
		if !exists && errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil || !exists || !measurementSnapshotSame(initial, current) {
			return nil, cleanup, fmt.Errorf("runtime_snapshot_source_changed")
		}
	}
	store, e := OpenRuntimeStoreReadOnly(scratch)
	if e != nil {
		return nil, cleanup, e
	}
	remove := cleanup
	cleanup = func() { _ = store.Close(); remove() }
	return store, cleanup, nil
}
