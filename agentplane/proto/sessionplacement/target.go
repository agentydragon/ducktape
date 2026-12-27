// Package sessionplacement builds Session placements and reads their target environments.
package sessionplacement

import (
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
)

// ForHarness places a Session on an exact environment. The central sampler
// uses the environment as its executor. Other harnesses run there directly.
// Callers validate the harness and resolve the environment before placement.
func ForHarness(harness sessionpb.Harness, target *sessionpb.ExactEnvironment) *sessionpb.SessionPlacement {
	if harness == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER {
		return &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{
			CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironment: target},
		}}
	}
	return &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
		EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: target, Harness: harness},
	}}
}

// Target returns the hosted environment or the central sampler's executor environment.
// An absent target remains nil so callers can apply their own admission or display rules.
func Target(placement *sessionpb.SessionPlacement) *sessionpb.ExactEnvironment {
	if hosted := placement.GetEnvironmentHosted(); hosted != nil {
		return hosted.GetEnvironment()
	}
	return placement.GetCentralSamplerV1().GetExecutorEnvironment()
}

// ValidExecutor accepts an exact Environment or the complete historical
// encoding. The old ServiceAccount was a copy of the target, never authority.
// A Runtime additionally checks the old scope against its own credential.
func ValidExecutor(destination *identitypb.SandboxDestination) bool {
	target, owner := destination.GetTarget(), destination.GetOwner()
	if target.GetUid() == "" {
		return false
	}
	if target.GetNamespace() == "" {
		return owner == nil
	}
	return target.GetName() != "" && owner.GetNamespace() == target.GetNamespace() && owner.GetName() == target.GetName()
}

// DestinationUID rejects mixed encodings, even when the two UIDs agree.
func DestinationUID(legacy *sessionpb.ExactEnvironment, uid string) string {
	if legacy == nil {
		return uid
	}
	if uid != "" {
		return ""
	}
	return legacy.GetUid()
}

// TargetUID accepts either placement encoding without changing retained bytes.
func TargetUID(p *sessionpb.SessionPlacement) string {
	if hosted := p.GetEnvironmentHosted(); hosted != nil {
		return DestinationUID(hosted.GetEnvironment(), hosted.GetEnvironmentUid())
	}
	central := p.GetCentralSamplerV1()
	return DestinationUID(central.GetExecutorEnvironment(), central.GetExecutorEnvironmentUid())
}

// NormalizeForComparison converts a private copy for receipt comparison only.
// Never discard unknown nested data or use the result to deliver queued work.
func NormalizeForComparison(p *sessionpb.SessionPlacement) bool {
	uid := TargetUID(p)
	if uid == "" {
		return false
	}
	if legacy := Target(p); legacy != nil && len(legacy.ProtoReflect().GetUnknown()) != 0 {
		return false
	}
	if hosted := p.GetEnvironmentHosted(); hosted != nil {
		hosted.Environment = nil
		hosted.EnvironmentUid = uid
	} else {
		central := p.GetCentralSamplerV1()
		central.ExecutorEnvironment = nil
		central.ExecutorEnvironmentUid = uid
	}
	return true
}
