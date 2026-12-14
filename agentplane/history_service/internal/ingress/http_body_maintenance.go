package ingress

import (
	"context"
	"errors"
	"log/slog"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// HTTPBodyMaintenance checks retained provenance under the Sampler's own
// service grant. It has no Push method and never acts as the recorded Identity.
type HTTPBodyMaintenance struct {
	ingresspb.UnimplementedHTTPBodyMaintenanceServer
	History        *storage.Store
	RequestTimeout time.Duration
}

func (s *HTTPBodyMaintenance) GetHTTPBodyHandoff(ctx context.Context, req *ingresspb.GetHTTPBodyHandoffRequest) (*ingresspb.GetHTTPBodyHandoffResponse, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	service, ok := admission.(auth.ServiceAdmission)
	if !ok {
		return nil, status.Error(codes.PermissionDenied, "HTTP body maintenance requires a direct Sampler service call")
	}
	id, err := uuid.Parse(req.GetSessionId())
	if err != nil || id.String() != req.GetSessionId() {
		return nil, status.Error(codes.InvalidArgument, "the Session ID must be a canonical UUID")
	}
	identity, executor := req.GetExecutionIdentity(), req.GetExecutor()
	ctx, cancel := context.WithTimeout(ctx, s.RequestTimeout)
	defer cancel()
	checkpoint, err := s.History.SamplerHTTPBodyHandoff(ctx, id, storage.ServiceWriter{SPIFFEID: service.Caller.SPIFFEID}, req.GetSourceId(),
		storage.Identity{Name: identity.GetName(), UID: identity.GetUid()},
		storage.Sandbox{Namespace: executor.GetNamespace(), Name: executor.GetName(), UID: executor.GetUid()})
	switch {
	case errors.Is(err, storage.ErrInvalidArgument):
		return nil, status.Error(codes.InvalidArgument, "a Session, journal source, execution Identity and executor are required")
	case errors.Is(err, storage.ErrWriterMismatch), errors.Is(err, storage.ErrNotFound):
		return nil, status.Error(codes.PermissionDenied, "no matching retained Sampler journal")
	case err != nil:
		slog.WarnContext(ctx, "read HTTP body handoff", "session_id", id, "error", err)
		return nil, status.Error(codes.Unavailable, "History checkpoint unavailable")
	}
	return &ingresspb.GetHTTPBodyHandoffResponse{Acknowledgement: &ingresspb.Acknowledgement{
		Cursor: checkpoint.Cursor, Sealed: checkpoint.Seal != nil, HttpBodyHandoff: true,
	}}, nil
}
