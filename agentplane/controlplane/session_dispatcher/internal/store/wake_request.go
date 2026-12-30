package store

import (
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

// WakeRequest identifies the caller charged for an automatic wake. The caller adds the target and
// the generation it expects.
func WakeRequest(attribution Attribution) *environmentpb.WakeEnvironmentRequest {
	if workload, ok := attribution.(*IdentityAttribution); ok {
		return identityWake(workload.Identity)
	}
	service := attribution.(*ServiceAttribution)
	if service.Action != nil {
		// The Action actor needs its broker grant; keep the effective Identity as attribution.
		return serviceWake(service.ActorSPIFFEID)
	}
	if service.Identity != nil {
		return identityWake(service.Identity)
	}
	return serviceWake(service.ActorSPIFFEID)
}

func identityWake(identity *identitypb.Identity) *environmentpb.WakeEnvironmentRequest {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_RequesterIdentityUid{RequesterIdentityUid: identity.GetUid()}}
}

func serviceWake(spiffeID string) *environmentpb.WakeEnvironmentRequest {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{ServiceSpiffeId: spiffeID}}
}
