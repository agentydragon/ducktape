package protosettings

import (
	"math"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
)

// CLEANUP(added 2026-12-16): remove Duration and OptionalDuration once no settings schema keeps a bare-number duration
//   field beside its google.protobuf.Duration replacement (the contract PRs drop them).

// DurationOr is value, or fallback when the setting is absent.
func DurationOr(value *durationpb.Duration, fallback time.Duration) time.Duration {
	if value == nil {
		return fallback
	}
	return value.AsDuration()
}

// Duration resolves a setting moving from a bare number of units to google.protobuf.Duration: value when set, else
// legacy units (a float64 keeps its fraction, rounded to the nanosecond). Pass the legacy getter, so an unset legacy
// field yields its schema default.
func Duration[N int32 | int64 | float64](value *durationpb.Duration, legacy N, unit time.Duration) time.Duration {
	if value != nil {
		return value.AsDuration()
	}
	if fractional, ok := any(legacy).(float64); ok {
		return time.Duration(math.Round(fractional * float64(unit)))
	}
	return time.Duration(legacy) * unit
}

// OptionalDuration is Duration for a setting without a schema default; ok is false when neither field is set.
func OptionalDuration[N int32 | int64 | float64](value *durationpb.Duration, legacy *N, unit time.Duration) (time.Duration, bool) {
	if value == nil && legacy == nil {
		return 0, false
	}
	var units N
	if legacy != nil {
		units = *legacy
	}
	return Duration(value, units, unit), true
}
