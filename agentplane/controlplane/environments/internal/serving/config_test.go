package serving

import (
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestValidateGrantedCreateIdleSuspendAfter(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after *durationpb.Duration
		valid bool
	}{
		{name: "omitted before rollout", valid: true},
		{name: "at minimum", after: durationpb.New(time.Minute), valid: true},
		{name: "above minimum", after: durationpb.New(7 * time.Minute), valid: true},
		{name: "explicit zero", after: durationpb.New(0)},
		{name: "below minimum", after: durationpb.New(time.Second)},
		{name: "overflows time.Duration", after: &durationpb.Duration{Seconds: 10_000_000_000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(&environmentsconfig.EnvironmentService{
				MinimumIdleSuspendAfter:       durationpb.New(time.Minute),
				GrantedCreateIdleSuspendAfter: tc.after,
			})
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "granted_create_idle_suspend_after") {
				t.Fatalf("Validate = %v, want a granted create idle suspend error", err)
			}
		})
	}
}
