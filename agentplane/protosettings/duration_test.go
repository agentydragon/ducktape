package protosettings

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
)

func TestDuration(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{"value wins", Duration(durationpb.New(1500*time.Millisecond), int32(9), time.Second), 1500 * time.Millisecond},
		{"legacy int32", Duration(nil, int32(250), time.Millisecond), 250 * time.Millisecond},
		{"legacy int64 days", Duration(nil, int64(7), 24*time.Hour), 7 * 24 * time.Hour},
		{"legacy fractional seconds", Duration(nil, 0.3, time.Second), 300 * time.Millisecond},
		{"neither", Duration(nil, int32(0), time.Second), 0},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, tc.got, tc.want)
		}
	}
}

func TestOptionalDuration(t *testing.T) {
	if got, ok := OptionalDuration[int32](nil, nil, time.Second); ok {
		t.Errorf("neither: got %s, set", got)
	}
	legacy := int32(3)
	if got, ok := OptionalDuration(nil, &legacy, time.Second); !ok || got != 3*time.Second {
		t.Errorf("legacy: got %s, %t", got, ok)
	}
	if got, ok := OptionalDuration(durationpb.New(time.Second), (*int32)(nil), time.Second); !ok || got != time.Second {
		t.Errorf("value: got %s, %t", got, ok)
	}
}
