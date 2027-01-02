package placement_test

import (
	"testing"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPlacementRequestRequiresExactTargetAndNativeHarness(t *testing.T) {
	target := "00000000-0000-4000-8000-000000000001"
	native := func(uid string, harness sessionpb.Harness) *dispatcherpb.CreateSessionRequest {
		return &dispatcherpb.CreateSessionRequest{Spec: &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
			EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: uid, Harness: harness},
		}}}}
	}
	central := func(uid string) *dispatcherpb.CreateSessionRequest {
		return &dispatcherpb.CreateSessionRequest{Spec: &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{
			CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: &uid},
		}}}}
	}
	for _, test := range []struct {
		name    string
		request *dispatcherpb.CreateSessionRequest
	}{
		{"missing spec", &dispatcherpb.CreateSessionRequest{}},
		{"missing placement", &dispatcherpb.CreateSessionRequest{Spec: &sessionpb.SessionSpec{}}},
		{"empty placement", &dispatcherpb.CreateSessionRequest{Spec: &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{}}}},
		{"native empty UID", native("", sessionpb.Harness_HARNESS_CODEX)},
		{"native invalid UID", native("not-a-uuid", sessionpb.Harness_HARNESS_CODEX)},
		{"native missing harness", native(target, sessionpb.Harness_HARNESS_UNSPECIFIED)},
		{"native central harness", native(target, sessionpb.Harness_HARNESS_CENTRAL_SAMPLER)},
		{"central empty UID", central("")},
		{"central zero UID", central("00000000-0000-0000-0000-000000000000")},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := placement.PlacementFromRequest(test.request); status.Code(err) != codes.InvalidArgument {
				t.Fatalf("PlacementFromRequest(%v) = %v, want InvalidArgument", test.request, err)
			}
		})
	}
	for _, test := range []struct {
		name    string
		request *dispatcherpb.CreateSessionRequest
		want    placement.SessionPlacement
	}{
		{"environment hosted", native(target, sessionpb.Harness_HARNESS_CODEX), placement.EnvironmentHosted},
		{"central sampler V1", central(target), placement.CentralSampler},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := placement.PlacementFromRequest(test.request)
			if err != nil || got != test.want {
				t.Fatalf("PlacementFromRequest = %q, %v; want %q", got, err, test.want)
			}
			if got := sessionplacement.TargetUID(test.request.GetSpec().GetPlacement()); got != target {
				t.Fatalf("Target = %v, want %v", got, target)
			}
		})
	}
}
