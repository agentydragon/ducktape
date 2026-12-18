package protosettings

import (
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
)

// DurationOr is value, or fallback when the setting is absent.
func DurationOr(value *durationpb.Duration, fallback time.Duration) time.Duration {
	if value == nil {
		return fallback
	}
	return value.AsDuration()
}
