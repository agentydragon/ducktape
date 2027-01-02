package placement

import (
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type SessionPlacement string

const (
	EnvironmentHosted SessionPlacement = "environment_hosted"
	CentralSampler    SessionPlacement = "central_sampler_v1"
)

func PlacementOf(spec *sessionpb.SessionSpec) SessionPlacement {
	placement := spec.GetPlacement()
	if placement == nil {
		return ""
	}
	switch placement.Kind.(type) {
	case *sessionpb.SessionPlacement_EnvironmentHosted:
		return EnvironmentHosted
	case *sessionpb.SessionPlacement_CentralSamplerV1:
		return CentralSampler
	default:
		return ""
	}
}

func PlacementFromRequest(request *dispatcherpb.CreateSessionRequest) (SessionPlacement, error) {
	if request.GetSpec() == nil {
		return "", status.Error(codes.InvalidArgument, "Session spec is required")
	}
	spec := request.GetSpec()
	uid := sessionplacement.TargetUID(spec.GetPlacement())
	switch PlacementOf(spec) {
	case EnvironmentHosted:
		if !canonicaluuid.Valid(uid) ||
			(spec.GetPlacement().GetEnvironmentHosted().GetHarness() != sessionpb.Harness_HARNESS_CLAUDE &&
				spec.GetPlacement().GetEnvironmentHosted().GetHarness() != sessionpb.Harness_HARNESS_CODEX) {
			return "", status.Error(codes.InvalidArgument, "environment_hosted requires an Environment UID and a native harness")
		}
		return EnvironmentHosted, nil
	case CentralSampler:
		if sessionplacement.HasNoExecutor(spec.GetPlacement()) {
			if request.SetupScript != nil || spec.GetCwd() != "" {
				return "", status.Error(codes.InvalidArgument, "a Sampler Session without an Environment cannot set setup_script or cwd")
			}
		} else if !canonicaluuid.Valid(uid) {
			return "", status.Error(codes.InvalidArgument, "central_sampler_v1 executor Environment UID must be a canonical UUID")
		}
		return CentralSampler, nil
	default:
		return "", status.Error(codes.InvalidArgument, "Session placement is required")
	}
}

func (p SessionPlacement) RequiresReadyExecutor() bool { return p == EnvironmentHosted }

func (p SessionPlacement) MatchesSpec(spec *sessionpb.SessionSpec) bool {
	return p != "" && PlacementOf(spec) == p
}
