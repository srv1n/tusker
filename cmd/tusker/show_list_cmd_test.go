package main

import (
	"testing"
)

func TestShiftPositional(t *testing.T) {
	args := Args{"_pos": "tasks\nAPP", "_pos0": "tasks", "_pos1": "APP"}
	shiftPositional(args)
	if args["_pos0"] != "APP" || args["_pos"] != "APP" || args["_pos1"] != "" {
		t.Fatalf("shift = %#v", args)
	}
}
