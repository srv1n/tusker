package main

import "os"

// durableSyncDisabled turns durableSync into a no-op. Only the test suite
// sets it: on macOS File.Sync is F_FULLFSYNC (~5ms) and fixtures write
// thousands of files. Crash-durability itself is not observable in a test.
var durableSyncDisabled bool

// durableSync flushes file (or a directory handle) to stable storage.
func durableSync(file *os.File) error {
	if durableSyncDisabled {
		return nil
	}
	return file.Sync()
}
