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

func decode(t testing.TB, data []byte) any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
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
	if !reflect.DeepEqual(decode(t, got), decode(t, want)) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// SameValue compares numbers by exact value, so 1, 1.0 and 1e0 are equivalent
// even when a database rewrites their spelling.
func SameValue(t testing.TB, got, want []byte) {
	t.Helper()
	if !reflect.DeepEqual(canonical(t, decode(t, got)), canonical(t, decode(t, want))) {
		t.Errorf("got %s, want %s", got, want)
	}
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
