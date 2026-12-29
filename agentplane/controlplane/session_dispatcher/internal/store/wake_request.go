package store

import (
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

// WakeRequest identifies the caller charged for an automatic wake, or returns nil for an
// unattributed row. The caller adds the target and the generation it expects.
func WakeRequest(attribution Attribution) *environmentpb.WakeEnvironmentRequest {
	switch attribution := attribution.(type) {
	case *ServiceAttribution:
		if attribution.Action != nil {
			// The Action actor needs its broker grant; keep the effective Identity as attribution.
			return serviceWake(attribution.ActorSPIFFEID)
		}
		if attribution.Identity != nil {
			return identityWake(attribution.Identity)
		}
		return serviceWake(attribution.ActorSPIFFEID)
	case *IdentityAttribution:
		return identityWake(attribution.Identity)
	default:
		return nil
	}
}

func identityWake(identity *identitypb.Identity) *environmentpb.WakeEnvironmentRequest {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_RequesterIdentityUid{RequesterIdentityUid: identity.GetUid()}}
}

func serviceWake(spiffeID string) *environmentpb.WakeEnvironmentRequest {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{ServiceSpiffeId: spiffeID}}
}
