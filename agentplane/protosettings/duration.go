package protosettings

import (
	"math"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
)

// Duration resolves a setting moving from a bare number of units to google.protobuf.Duration: current when set, else
// legacy whole units (a float64 keeps its fraction, rounded to the nanosecond). Zero when neither is set, so the caller
// keeps its default.
// CLEANUP(added 2026-12-16): remove with the last legacy number field (duration contract PRs).
func Duration[N int32 | int64 | float64](current *durationpb.Duration, legacy N, unit time.Duration) time.Duration {
	if current != nil {
		return current.AsDuration()
	}
	if fractional, ok := any(legacy).(float64); ok {
		return time.Duration(math.Round(fractional * float64(unit)))
	}
	return time.Duration(legacy) * unit
}
