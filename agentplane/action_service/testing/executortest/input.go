package executortest

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"
)

// AssertProperties checks the advertised fields of a closed Action input schema.
func AssertProperties(t *testing.T, schema json.RawMessage, wantProperties, wantRequired []string) {
	t.Helper()
	var object struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
		Additional *bool                      `json:"additionalProperties"`
	}
	if err := json.Unmarshal(schema, &object); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	if got := slices.Sorted(maps.Keys(object.Properties)); !reflect.DeepEqual(got, wantProperties) {
		t.Errorf("schema properties = %v, want %v", got, wantProperties)
	}
	gotRequired := append([]string(nil), object.Required...)
	wantRequiredSorted := append([]string(nil), wantRequired...)
	slices.Sort(gotRequired)
	slices.Sort(wantRequiredSorted)
	if !reflect.DeepEqual(gotRequired, wantRequiredSorted) {
		t.Errorf("schema required = %v, want %v", gotRequired, wantRequiredSorted)
	}
	if object.Additional == nil || *object.Additional {
		t.Errorf("schema additionalProperties = %v, want false", object.Additional)
	}
}
