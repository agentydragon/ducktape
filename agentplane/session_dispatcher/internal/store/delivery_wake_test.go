package store

import (
	"testing"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/protobuf/proto"
)

const fakeWakeServiceSPIFFEID = "spiffe://fake-wake-service.invalid/runner"

func TestWakeRequestMapsActionAttributionToServiceAndPreservesOtherKinds(t *testing.T) {
	identity := &identitypb.Identity{Name: "fake-wake-identity", Uid: "fake-identity-incarnation"}
	delegated := &ServiceAttribution{
		ActorSPIFFEID: peertls.ActionsURI,
		Identity:      identity,
		Action:        &ActionCorrelation{RequestID: "fake-action-request", ExecutionID: "fake-action-execution"},
	}
	byService := func(spiffeID string) *environmentpb.WakeEnvironmentRequest {
		return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{ServiceSpiffeId: spiffeID}}
	}
	byIdentity := &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_RequesterIdentity{RequesterIdentity: &identitypb.IdentitySelector{Uid: identity.GetUid()}}}

	for _, tc := range []struct {
		name        string
		attribution Attribution
		want        *environmentpb.WakeEnvironmentRequest
	}{
		{name: "Action actor", attribution: delegated, want: byService(peertls.ActionsURI)},
		{name: "direct service", attribution: &ServiceAttribution{ActorSPIFFEID: fakeWakeServiceSPIFFEID}, want: byService(fakeWakeServiceSPIFFEID)},
		{
			name:        "service delegation without Action proof",
			attribution: &ServiceAttribution{ActorSPIFFEID: fakeWakeServiceSPIFFEID, Identity: identity}, want: byIdentity,
		},
		{name: "Identity workload", attribution: &IdentityAttribution{Identity: identity}, want: byIdentity},
		{name: "unattributed", attribution: nil, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := WakeRequest(tc.attribution); !proto.Equal(got, tc.want) {
				t.Fatalf("wake request = %v, want %v", got, tc.want)
			}
		})
	}
	if delegated.Identity != identity || delegated.Action == nil {
		t.Fatalf("Action attribution was changed: %#v", delegated)
	}
}
