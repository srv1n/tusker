package v7schema

import "testing"

func TestStateRevIgnoresStateRevField(t *testing.T) {
	data := map[string]any{"id": "VSD-T-0011", "state_rev": "sha256:old"}
	without := map[string]any{"id": "VSD-T-0011"}
	if StateRev(data, "body") != StateRev(without, "body") {
		t.Fatal("StateRev should ignore existing state_rev")
	}
}

func TestStateRevCanonicalizesNilSlicesLikeSerializedYAML(t *testing.T) {
	withNilSlice := map[string]any{"id": "VSD-T-0011", "domains": []string(nil)}
	withEmptySlice := map[string]any{"id": "VSD-T-0011", "domains": []any{}}
	if StateRev(withNilSlice, "body") != StateRev(withEmptySlice, "body") {
		t.Fatal("StateRev should treat nil slices as serialized empty sequences")
	}
}
