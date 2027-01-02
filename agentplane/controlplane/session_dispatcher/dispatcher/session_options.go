package dispatcher

import (
	"context"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func validateSessionOptions(options *dispatcherpb.SessionOptions) error {
	if len(options.ProtoReflect().GetUnknown()) != 0 {
		return status.Error(codes.InvalidArgument, "Session options contain unknown fields")
	}
	return nil
}

func (s *Service) UpdateSessionOptions(ctx context.Context, request *dispatcherpb.UpdateSessionOptionsRequest) (*dispatcherpb.UpdateSessionOptionsResponse, error) {
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	if !isAppCaller(caller) {
		return nil, status.Error(codes.PermissionDenied, "only the operator may set Session options")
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
	// No field is mutable until its declaration defines when changes take effect.
	if len(mask.GetPaths()) != 0 {
		return nil, status.Error(codes.InvalidArgument, "update_mask names an immutable Session option")
	}
	row, err := s.Store.GetSession(ctx, request.GetSessionId())
	if err != nil {
		return nil, apiError(err)
	}
	session, err := s.describeSession(ctx, row)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.UpdateSessionOptionsResponse{Session: session}, nil
}
