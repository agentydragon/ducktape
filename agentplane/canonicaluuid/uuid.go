// Package canonicaluuid validates UUIDs used as object IDs.
package canonicaluuid

import (
	"errors"

	"github.com/google/uuid"
)

// ErrNonCanonical distinguishes a UUID in an alternate spelling from malformed input.
var ErrNonCanonical = errors.New("noncanonical UUID")

// Parse accepts any spelling of a nonzero UUID and imposes no version constraint.
func Parse(text string) (uuid.UUID, error) {
	id, err := uuid.Parse(text)
	if err != nil {
		return uuid.Nil, err
	}
	if id == uuid.Nil {
		return uuid.Nil, errors.New("zero UUID")
	}
	return id, nil
}

// ParseCanonical requires the lowercase, hyphenated spelling of an object ID.
func ParseCanonical(text string) (uuid.UUID, error) {
	id, err := Parse(text)
	if err != nil {
		return uuid.Nil, err
	}
	if id.String() != text {
		return uuid.Nil, ErrNonCanonical
	}
	return id, nil
}

// Valid reports whether text is a canonical object ID.
func Valid(text string) bool {
	_, err := ParseCanonical(text)
	return err == nil
}
