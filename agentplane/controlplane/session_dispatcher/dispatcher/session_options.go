package dispatcher

import (
	"context"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SamplingOptionMethods is separate from configurable Dispatcher caller grants.
func SamplingOptionMethods() (auth.Methods, error) {
	samplerOnly, err := auth.Services([]string{peertls.CentralSamplerURI})
	if err != nil {
		return nil, err
	}
	return auth.Methods{dispatcherpb.SessionDispatcherService_ReadSessionOptions_FullMethodName: samplerOnly}, nil
}

func validateSessionOptions(options *dispatcherpb.SessionOptions) error {
	if len(options.ProtoReflect().GetUnknown()) != 0 {
		return status.Error(codes.InvalidArgument, "Session options contain unknown fields")
	}
	switch options.GetMidRequestInput() {
	case dispatcherpb.SessionOptions_MID_REQUEST_INPUT_UNSPECIFIED,
		dispatcherpb.SessionOptions_MID_REQUEST_INPUT_WAIT,
		dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT:
		return nil
	default:
		return status.Error(codes.InvalidArgument, "unknown mid_request_input")
	}
}

// Option support belongs to the host. WAIT and CUT currently work on every
// central Sampler route; Environment-hosted harnesses have no mapping yet.
func (s *Service) validateHostSessionOptions(ctx context.Context, host placement.SessionPlacement, options *dispatcherpb.SessionOptions) error {
	if options.GetMidRequestInput() == dispatcherpb.SessionOptions_MID_REQUEST_INPUT_UNSPECIFIED {
		return nil
	}
	switch host {
	case placement.EnvironmentHosted:
		return status.Error(codes.FailedPrecondition, "the Environment-hosted harness does not support explicit mid_request_input")
	case placement.CentralSampler:
		if s.CheckSamplerMidRequestInput == nil {
			return status.Error(codes.FailedPrecondition, "the central Sampler does not support explicit mid_request_input")
		}
		return s.CheckSamplerMidRequestInput(ctx)
	default:
		return status.Error(codes.InvalidArgument, "Session placement is required")
	}
}

func (s *Service) ReadSessionOptions(ctx context.Context, request *dispatcherpb.ReadSessionOptionsRequest) (*dispatcherpb.ReadSessionOptionsResponse, error) {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	service, ok := admitted.(auth.ServiceAdmission)
	if !ok || service.Caller.SPIFFEID != peertls.CentralSamplerURI {
		return nil, status.Error(codes.PermissionDenied, "only the central Sampler may read sampling options")
	}
	if err := canonicalSessionID(request.GetSessionId()); err != nil {
		return nil, err
	}
	options, err := s.Store.ReadSessionOptions(ctx, request.GetSessionId())
	if err != nil {
		return nil, apiError(ctx, err)
	}
	return &dispatcherpb.ReadSessionOptionsResponse{Options: options}, nil
}

func (s *Service) UpdateSessionOptions(ctx context.Context, request *dispatcherpb.UpdateSessionOptionsRequest) (*dispatcherpb.UpdateSessionOptionsResponse, error) {
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	if _, admin := caller.(store.AdminActionCaller); !admin && !isAppCaller(caller) {
		return nil, status.Error(codes.PermissionDenied, "Session options require the App or an approved Sessions admin Action")
	}
	if err := canonicalSessionID(request.GetSessionId()); err != nil {
		return nil, err
	}
	options, mask := request.GetOptions(), request.GetUpdateMask()
	if options == nil || mask == nil {
		return nil, status.Error(codes.InvalidArgument, "options and update_mask are required")
	}
	if err := validateSessionOptions(options); err != nil {
		return nil, err
	}
	if !mask.IsValid(options) {
		return nil, status.Error(codes.InvalidArgument, "update_mask contains an unknown Session option path")
	}
	for _, path := range mask.GetPaths() {
		if path != "mid_request_input" {
			return nil, status.Error(codes.InvalidArgument, "update_mask names an immutable Session option")
		}
	}
	row, err := s.Store.GetSessionForCaller(ctx, request.GetSessionId(), caller)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	// The host kind is immutable. The capability RPC doesn't need a row lock.
	if err := s.validateHostSessionOptions(ctx, row.Placement, options); err != nil {
		return nil, err
	}
	if len(mask.GetPaths()) != 0 {
		row, err = s.Store.SetSessionOptions(ctx, request.GetSessionId(), caller, options)
		if err != nil {
			return nil, apiError(ctx, err)
		}
	}
	session, err := s.describeSession(ctx, row)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	return &dispatcherpb.UpdateSessionOptionsResponse{Session: session}, nil
}
