// Package jsonassert compares JSON documents without rounding large numbers.
package jsonassert

import (
	"bytes"
	"encoding/json"
	"io"
	"math/big"
	"reflect"
	"testing"
)

// Decode reads one fixture document. Numbers in interface fields stay json.Number
// so a projection can rearrange fields without rounding integer IDs.
func Decode[T any](t testing.TB, data []byte) T {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value T
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode JSON %q: %v", data, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		t.Fatalf("trailing data after JSON value in %q", data)
	}
	return value
}

// RequireEqual stops on a mismatch, including a change in number spelling.
func RequireEqual(t testing.TB, got, want []byte) {
	t.Helper()
	if !reflect.DeepEqual(Decode[any](t, got), Decode[any](t, want)) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// SameValue compares numbers by exact value, so 1, 1.0 and 1e0 are equivalent
// even when a database rewrites their spelling.
func SameValue(t testing.TB, got, want []byte) {
	t.Helper()
	if !equalValue(t, got, want) {
		t.Errorf("got %s, want %s", got, want)
	}
}

// SameMarshaledValue compares the JSON representations of Go values, including
// json.RawMessage fixtures. Plain []byte would marshal as base64, use SameValue
// for already encoded documents.
func SameMarshaledValue(t testing.TB, what string, got, want any) {
	t.Helper()
	encode := func(value any) []byte {
		t.Helper()
		data, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatalf("marshal %s: %v", what, err)
		}
		return data
	}
	a, b := encode(got), encode(want)
	if !equalValue(t, a, b) {
		t.Errorf("%s: got\n%s\nwant\n%s", what, a, b)
	}
}

func equalValue(t testing.TB, got, want []byte) bool {
	t.Helper()
	return reflect.DeepEqual(canonical(t, Decode[any](t, got)), canonical(t, Decode[any](t, want)))
}

// exactNumber is a JSON number by value.
type exactNumber string

func canonical(t testing.TB, value any) any {
	t.Helper()
	switch value := value.(type) {
	case json.Number:
		number, ok := new(big.Rat).SetString(string(value))
		if !ok {
			t.Fatalf("%s is not a number", value)
		}
		return exactNumber(number.RatString())
	case []any:
		for i, element := range value {
			value[i] = canonical(t, element)
		}
	case map[string]any:
		for key, element := range value {
			value[key] = canonical(t, element)
		}
	}
	return value
}
