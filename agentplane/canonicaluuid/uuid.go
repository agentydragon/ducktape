// Package canonicaluuid checks IDs used verbatim as keys. Callers that accept
// alternate spellings and normalize them should use uuid.Parse directly.
package canonicaluuid

import (
	"errors"

	"github.com/google/uuid"
)

// ErrNonCanonical distinguishes a UUID in an alternate spelling from malformed input.
var ErrNonCanonical = errors.New("noncanonical UUID")

// Parse accepts lowercase, hyphenated UUIDs, including the all-zero UUID.
func Parse(text string) (uuid.UUID, error) {
	id, err := uuid.Parse(text)
	if err != nil {
		return uuid.Nil, err
	}
	if id.String() != text {
		return uuid.Nil, ErrNonCanonical
	}
	return id, nil
}

// Valid reports whether text is already in canonical form.
func Valid(text string) bool {
	_, err := Parse(text)
	return err == nil
}

// ValidNonzero also excludes the zero UUID used for absent identity pins.
func ValidNonzero(text string) bool {
	id, err := Parse(text)
	return err == nil && id != uuid.Nil
}
