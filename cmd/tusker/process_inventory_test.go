package main

import (
	"testing"
)

func openInventoryTestStore(t *testing.T) *RuntimeStore {
	t.Helper()
	t.Setenv("TUSKER_STATE_ROOT", t.TempDir())
	store, err := OpenRuntimeStore(DefaultStateRoot())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}
