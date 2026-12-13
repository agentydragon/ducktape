package canonicaluuid

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCanonicalSpellingAndZeroPolicy(t *testing.T) {
	const key = "abcdefab-cdef-4abc-8def-abcdefabcdef"
	for _, text := range []string{key, uuid.Nil.String()} {
		id, err := Parse(text)
		if err != nil || id.String() != text || !Valid(text) || ValidNonzero(text) != (text == key) {
			t.Errorf("Parse(%q) = %v, %v, valid = %t, nonzero = %t", text, id, err, Valid(text), ValidNonzero(text))
		}
	}
	for _, tc := range []struct {
		text      string
		alternate bool
	}{
		{strings.ToUpper(key), true},
		{strings.ReplaceAll(key, "-", ""), true},
		{"{" + key + "}", true},
		{"urn:uuid:" + key, true},
		{"", false},
		{"not-a-uuid", false},
	} {
		_, err := Parse(tc.text)
		if err == nil || errors.Is(err, ErrNonCanonical) != tc.alternate || Valid(tc.text) || ValidNonzero(tc.text) {
			t.Errorf("Parse(%q) error = %v, want rejection (alternate spelling = %t)", tc.text, err, tc.alternate)
		}
	}
}
