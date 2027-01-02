package dispatcher

import (
	"bytes"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/protobuf/proto"
)

func TestDescribeSessionKeepsPlacementAndHidesPrivateInstructions(t *testing.T) {
	target := "00000000-0000-4000-8000-000000000001"
	for _, test := range []struct {
		harness sessionpb.Harness
		kind    placement.SessionPlacement
	}{
		{sessionpb.Harness_HARNESS_CODEX, placement.EnvironmentHosted},
		{sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, placement.CentralSampler},
	} {
		t.Run(string(test.kind), func(t *testing.T) {
			spec := &sessionpb.SessionSpec{
				Placement: func() *sessionpb.SessionPlacement {
					if test.kind == placement.CentralSampler {
						return &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{
							CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: new(target)},
						}}
					}
					return &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
						EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: target, Harness: test.harness},
					}}
				}(),
				Instructions: "private opening instructions",
			}
			row := &store.Session{
				SessionID: target, EnvironmentUID: target,
				Placement: test.kind, Spec: spec, State: store.SessionWaitingState, CreatedAt: time.Now(), UpdatedAt: time.Now(),
			}
			opening, err := DescribeSession(row)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := proto.Marshal(opening)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(encoded, []byte(spec.Instructions)) {
				t.Fatal("opening read exposed private Session instructions")
			}
			decoded := &dispatcherpb.Session{}
			if err := proto.Unmarshal(encoded, decoded); err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(decoded.GetPlacement(), spec.GetPlacement()) {
				t.Fatalf("opening placement = %v, want shared placement %v", decoded.GetPlacement(), spec.GetPlacement())
			}
		})
	}
}
