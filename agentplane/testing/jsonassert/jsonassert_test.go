package jsonassert

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestNumberComparison(t *testing.T) {
	compare := func(got, want string, sameTokens, sameValue bool) {
		t.Helper()
		a, b := Decode[any](t, []byte(got)), Decode[any](t, []byte(want))
		if reflect.DeepEqual(a, b) != sameTokens {
			t.Errorf("comparing %s and %s with original number tokens, want equal=%t", got, want, sameTokens)
		}
		if equalValue(t, []byte(got), []byte(want)) != sameValue {
			t.Errorf("comparing %s and %s by value, want equal=%t", got, want, sameValue)
		}
	}
	compare(`{"a": 9007199254740993, "duplicate": 1, "duplicate": 2}`, `{"duplicate":2,"a":9007199254740993}`, true, true)
	compare(`{"id":9007199254740993}`, `{"id":9007199254740992}`, false, false)
	compare(`{"number":[1, 0.1, 1e2]}`, `{"number":[1.0, 1e-1, 100]}`, false, true)
	compare(`[1]`, `["1"]`, false, false)
}

func TestProjectionPreservesLargeIDs(t *testing.T) {
	const id = 9007199254740993
	views := Decode[[]map[string]any](t, []byte(`[{"key":"repo","cursor":9007199254740993.0}]`))
	byKey := map[string]any{views[0]["key"].(string): views[0]["cursor"]}
	SameMarshaledValue(t, "cursor", byKey, map[string]uint64{"repo": id})
	SameMarshaledValue(t, "cursor", byKey, json.RawMessage(`{"repo":9007199254740993}`))
}
