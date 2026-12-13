package jsonassert

import (
	"reflect"
	"testing"
)

func TestNumberComparison(t *testing.T) {
	compare := func(got, want string, sameTokens, sameValue bool) {
		t.Helper()
		a, b := decode(t, []byte(got)), decode(t, []byte(want))
		if reflect.DeepEqual(a, b) != sameTokens {
			t.Errorf("comparing %s and %s with original number tokens, want equal=%t", got, want, sameTokens)
		}
		if reflect.DeepEqual(canonical(t, a), canonical(t, b)) != sameValue {
			t.Errorf("comparing %s and %s by value, want equal=%t", got, want, sameValue)
		}
	}
	compare(`{"a": 9007199254740993, "duplicate": 1, "duplicate": 2}`, `{"duplicate":2,"a":9007199254740993}`, true, true)
	compare(`{"id":9007199254740993}`, `{"id":9007199254740992}`, false, false)
	compare(`{"number":[1, 0.1, 1e2]}`, `{"number":[1.0, 1e-1, 100]}`, false, true)
	compare(`[1]`, `["1"]`, false, false)
}
