// Package sessionplacement builds Session placements and reads their target environments.
package sessionplacement

import (
	"google.golang.org/protobuf/encoding/protowire"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
)

// ForHarness places a Session on an exact environment. The central sampler
// uses the environment as its executor. Other harnesses run there directly.
// Callers validate the harness and resolve the environment before placement.
func ForHarness(harness sessionpb.Harness, uid string) *sessionpb.SessionPlacement {
	if harness == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER {
		return &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{
			CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: &uid},
		}}
	}
	return &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
		EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: uid, Harness: harness},
	}}
}

// TargetUID requires a direct UID. Reserved field 1 held a nested target.
// Reject it even alongside a matching UID, and preserve all other unknowns.
func TargetUID(p *sessionpb.SessionPlacement) string {
	if host := p.GetEnvironmentHosted(); host != nil {
		return directUID(host.GetEnvironmentUid(), host.ProtoReflect().GetUnknown())
	}
	if central := p.GetCentralSamplerV1(); central != nil {
		return directUID(central.GetExecutorEnvironmentUid(), central.ProtoReflect().GetUnknown())
	}
	return ""
}

// ValidHistoryAttachment accepts an absent placement on early snapshots and a central
// Sampler placement without an executor. Hosted snapshots still need a direct UID.
func ValidHistoryAttachment(p *sessionpb.SessionPlacement) bool {
	return p == nil || TargetUID(p) != "" || HasNoExecutor(p)
}

// HasNoExecutor reports that central Sampler placement omits its fixed executor.
func HasNoExecutor(p *sessionpb.SessionPlacement) bool {
	central := p.GetCentralSamplerV1()
	return central != nil && central.ExecutorEnvironmentUid == nil && validTargetWire(central.ProtoReflect().GetUnknown())
}

func directUID(uid string, wire []byte) string {
	if !validTargetWire(wire) {
		return ""
	}
	return uid
}

func validTargetWire(wire []byte) bool {
	for len(wire) > 0 {
		num, _, n := protowire.ConsumeField(wire)
		if n < 0 || num == 1 {
			return false
		}
		wire = wire[n:]
	}
	return true
}

// ValidExecutor requires a direct Environment UID without routing names or an owner.
func ValidExecutor(destination *identitypb.EnvironmentDestination) bool {
	target := destination.GetTarget()
	return target.GetUid() != "" && target.GetNamespace() == "" && target.GetName() == "" && destination.GetOwner() == nil
}
