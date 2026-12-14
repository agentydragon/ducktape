package store

import (
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

// WakeRequest names the requester whose automatic-wake policy and budget a wake for a row spends; the name is retained locally for budget accounting. Returns nil for an
// unattributed row. The caller adds the target and the generation it expects.
func WakeRequest(attribution Attribution) (*environmentpb.WakeEnvironmentRequest, string) {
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
		return nil, ""
	}
}

func identityWake(identity *identitypb.Identity) (*environmentpb.WakeEnvironmentRequest, string) {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_RequesterIdentity{RequesterIdentity: &identitypb.IdentitySelector{Uid: identity.GetUid()}}}, identity.GetName()
}

func serviceWake(spiffeID string) (*environmentpb.WakeEnvironmentRequest, string) {
	return &environmentpb.WakeEnvironmentRequest{Requester: &environmentpb.WakeEnvironmentRequest_ServiceSpiffeId{ServiceSpiffeId: spiffeID}}, ""
}
