package canonicaluuid

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCanonicalSpellingAndZeroPolicy(t *testing.T) {
	const key = "abcdefab-cdef-4abc-8def-abcdefabcdef"
	for _, text := range []string{key, "018f4e32-6632-7e7f-83dd-7f90ccf84f68"} {
		id, err := ParseCanonical(text)
		if err != nil || id.String() != text || !Valid(text) {
			t.Errorf("Parse(%q) = %v, %v, valid = %t", text, id, err, Valid(text))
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
		{uuid.Nil.String(), false},
		{strings.Repeat("0", 32), false},
		{"{" + uuid.Nil.String() + "}", false},
		{"", false},
		{"not-a-uuid", false},
	} {
		if _, err := Parse(tc.text); (err == nil) != tc.alternate {
			t.Errorf("Parse(%q) error = %v", tc.text, err)
		}
		_, err := ParseCanonical(tc.text)
		if err == nil || errors.Is(err, ErrNonCanonical) != tc.alternate || Valid(tc.text) {
			t.Errorf("Parse(%q) error = %v, want rejection (alternate spelling = %t)", tc.text, err, tc.alternate)
		}
	}
}
