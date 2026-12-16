// Package settingstest inspects settings validation failures in tests.
package settingstest

import (
	"errors"
	"testing"

	"buf.build/go/protovalidate"
)

// RuleIDs lists the protovalidate rule IDs err carries, failing the test when err wraps no
// *protovalidate.ValidationError.
func RuleIDs(t testing.TB, err error) []string {
	t.Helper()
	var invalid *protovalidate.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("error %v (%T), want a settings rule violation", err, err)
	}
	ids := make([]string, 0, len(invalid.Violations))
	for _, violation := range invalid.Violations {
		ids = append(ids, violation.Proto.GetRuleId())
	}
	return ids
}
