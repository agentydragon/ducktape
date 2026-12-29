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
			CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: uid},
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

func directUID(uid string, wire []byte) string {
	for len(wire) > 0 {
		num, _, n := protowire.ConsumeField(wire)
		if n < 0 || num == 1 {
			return ""
		}
		wire = wire[n:]
	}
	return uid
}

// ValidExecutor accepts an exact Environment by UID alone. Legacy senders
// that also supplied an owner and target namespace/name are rewritten by
// the executor_uids background migrations; retained configurations that
// still carry them are refused until the migration visits them.
func ValidExecutor(destination *identitypb.SandboxDestination) bool {
	target := destination.GetTarget()
	return target.GetUid() != "" && target.GetNamespace() == "" && target.GetName() == "" && destination.GetOwner() == nil
}

// ValidExecutorLegacy accepts an exact Environment or the complete
// historical encoding. Only the Session store uses it: retained legacy
// configurations stay readable and retryable until the background
// migration rewrites them. Live-use gates use ValidExecutor.
func ValidExecutorLegacy(destination *identitypb.SandboxDestination) bool {
	target, owner := destination.GetTarget(), destination.GetOwner()
	if target.GetUid() == "" {
		return false
	}
	if target.GetNamespace() == "" {
		return owner == nil
	}
	return target.GetName() != "" && owner.GetNamespace() == target.GetNamespace() && owner.GetName() == target.GetName()
}
