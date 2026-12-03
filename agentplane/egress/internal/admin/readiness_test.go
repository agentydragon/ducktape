package admin

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"
)

func TestReadinessNeedsLivePolicyAndAcknowledgedWrites(t *testing.T) {
	for _, test := range []struct {
		name    string
		index   fakeIndex
		history fakeHistory
		want    bool
	}{
		{"healthy", healthyIndex(), fakeHistory{Available: proto.Bool(true)}, true},
		{"failing", failingIndex(), fakeHistory{Available: proto.Bool(true)}, false},
		{"draining", drainingIndex(), fakeHistory{Available: proto.Bool(true)}, false},
		{"history unavailable", healthyIndex(), fakeHistory{Available: proto.Bool(false)}, false},
		// No write has succeeded or failed yet, which is not the same as the latest having failed.
		{"no write attempted", healthyIndex(), fakeHistory{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := Readiness(test.index, test.history)(context.Background()); got != test.want {
				t.Errorf("readiness = %v, want %v", got, test.want)
			}
		})
	}
}

func TestInferenceReadinessDoesNotDependOnDecisionHistory(t *testing.T) {
	ready := true
	inference := InferenceReadiness(healthyIndex(), func() bool { return ready })
	if !inference(context.Background()) {
		t.Fatal("inference is unready while policy and its endpoint are ready")
	}
	if Readiness(healthyIndex(), fakeHistory{Available: proto.Bool(false)})(context.Background()) {
		t.Fatal("ordinary egress is ready while decision history is unavailable")
	}

	ready = false
	if inference(context.Background()) {
		t.Fatal("inference is ready while its endpoint is unready")
	}
	if InferenceReadiness(failingIndex(), func() bool { return true })(context.Background()) {
		t.Fatal("inference is ready while policy is unavailable")
	}
}
