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
		uid, _ := retainedTarget(hosted.GetEnvironmentUid(), hosted.ProtoReflect().GetUnknown())
		return uid
	}
	central := placement.GetCentralSamplerV1()
	if central == nil {
		return ""
	}
	uid, _ := retainedTarget(central.GetExecutorEnvironmentUid(), central.ProtoReflect().GetUnknown())
	return uid
}

// MatchesHost checks a hosted announcement against its authenticated Environment.
// A legacy name, when present, is an additional pin and never substitutes for the UID.
func MatchesHost(host *sessionpb.EnvironmentHostedPlacement, uid, name string) bool {
	if host == nil || uid == "" {
		return false
	}
	got, legacy := retainedTarget(host.GetEnvironmentUid(), host.ProtoReflect().GetUnknown())
	if got != uid {
		return false
	}
	pin, ok := uniqueBytes(legacy, 1)
	return ok && (pin == nil || string(pin) == name)
}

// Keep the original nested target available to readers that can verify its name.
func retainedTarget(uid string, unknown []byte) (string, []byte) {
	legacy, ok := uniqueBytes(unknown, 1)
	if !ok {
		return "", nil
	}
	if legacy == nil {
		return uid, nil
	}
	if uid != "" {
		return "", nil
	}
	value, ok := uniqueBytes(legacy, 2)
	if !ok {
		return "", nil
	}
	return string(value), legacy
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

// ValidExecutor accepts an exact Environment by UID alone. Legacy senders
// that also supplied an owner and target namespace/name are rewritten by
// the executor_uids background migrations; retained configurations that
// still carry them are refused until the migration visits them.
func ValidExecutor(destination *identitypb.SandboxDestination) bool {
	target := destination.GetTarget()
	return target.GetUid() != "" && target.GetNamespace() == "" && target.GetName() == "" && destination.GetOwner() == nil
}

// ValidExecutorLegacy accepts an exact Environment or the complete
// historical encoding. Only journal protection reads use it: retained
// legacy configurations stay protectable until the background migration
// rewrites them, and the binding comparison against History's stored pin
// fences a changed executor.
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
