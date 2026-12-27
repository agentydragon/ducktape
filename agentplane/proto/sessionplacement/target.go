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

// TargetUID also reads retained binary placements. Reject ambiguous encodings:
// field 1 used to contain a message with name (1) and UID (2).
func TargetUID(placement *sessionpb.SessionPlacement) string {
	if hosted := placement.GetEnvironmentHosted(); hosted != nil {
		return retainedUID(hosted.GetEnvironmentUid(), hosted.ProtoReflect().GetUnknown())
	}
	central := placement.GetCentralSamplerV1()
	if central == nil {
		return ""
	}
	return retainedUID(central.GetExecutorEnvironmentUid(), central.ProtoReflect().GetUnknown())
}

func retainedUID(uid string, unknown []byte) string {
	legacy, ok := uniqueBytes(unknown, 1)
	if !ok {
		return ""
	}
	if legacy == nil {
		return uid
	}
	if uid != "" {
		return ""
	}
	value, ok := uniqueBytes(legacy, 2)
	if !ok {
		return ""
	}
	return string(value)
}

func uniqueBytes(wire []byte, field protowire.Number) ([]byte, bool) {
	var found []byte
	for len(wire) > 0 {
		num, typ, n := protowire.ConsumeField(wire)
		if n < 0 {
			return nil, false
		}
		if num == field {
			if typ != protowire.BytesType || found != nil {
				return nil, false
			}
			_, _, tag := protowire.ConsumeTag(wire)
			value, size := protowire.ConsumeBytes(wire[tag:n])
			if size <= 0 || len(value) == 0 {
				return nil, false
			}
			found = value
		}
		wire = wire[n:]
	}
	return found, true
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

// SetTargetUID rewrites a valid placement in place, retaining unrelated fields.
func SetTargetUID(p *sessionpb.SessionPlacement, uid string) bool {
	if TargetUID(p) == "" || uid == "" {
		return false
	}
	hosted := p.GetEnvironmentHosted()
	central := p.GetCentralSamplerV1()
	msg := central.ProtoReflect()
	if hosted != nil {
		msg = hosted.ProtoReflect()
	}
	wire := msg.GetUnknown()
	var retained []byte
	for len(wire) > 0 {
		num, _, n := protowire.ConsumeField(wire)
		if n < 0 {
			return false
		}
		if num != 1 {
			retained = append(retained, wire[:n]...)
		}
		wire = wire[n:]
	}
	msg.SetUnknown(retained)
	if hosted != nil {
		hosted.EnvironmentUid = uid
	} else {
		central.ExecutorEnvironmentUid = uid
	}
	return true
}
