package ingress

import (
	"context"
	"errors"
	"log/slog"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type NativeJournalPlacement struct {
	ingresspb.UnimplementedNativeJournalPlacementServiceServer
	History        *storage.Store
	RequestTimeout time.Duration
}

func (s *NativeJournalPlacement) TransferSealed(ctx context.Context, req *ingresspb.TransferSealedRequest) (*ingresspb.TransferSealedResponse, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := admission.(auth.ServiceAdmission); !ok {
		return nil, status.Error(codes.PermissionDenied, "placement requires a direct service call")
	}
	identity, target := req.GetExecutionIdentity(), req.GetDestination()
	uid := sessionplacement.DestinationUID(target, req.GetDestinationEnvironmentUid())
	if target != nil && target.GetName() == "" {
		return nil, status.Error(codes.InvalidArgument, "named destination requires a name")
	}
	for _, value := range []string{req.GetPreviousEnvironmentUid(), uid, identity.GetUid(), req.GetSeal().GetIncarnationUid()} {
		if id, err := uuid.Parse(value); err != nil || id == uuid.Nil || id.String() != value {
			return nil, status.Error(codes.InvalidArgument, "placement requires canonical UUIDs")
		}
	}
	id, err := uuid.Parse(req.GetSessionId())
	if err != nil || id == uuid.Nil || id.String() != req.GetSessionId() {
		return nil, status.Error(codes.InvalidArgument, "invalid Session ID")
	}
	ctx, cancel := context.WithTimeout(ctx, s.RequestTimeout)
	defer cancel()
	err = s.History.TransferSealedNative(ctx, id, storage.Identity{Name: identity.GetName(), UID: identity.GetUid()},
		req.GetPreviousEnvironmentUid(), storage.Environment{Name: target.GetName(), UID: uid}, req.GetSeal())
	switch {
	case err == nil:
		return &ingresspb.TransferSealedResponse{}, nil
	case errors.Is(err, storage.ErrInvalidArgument):
		return nil, status.Error(codes.InvalidArgument, "invalid native journal binding")
	case errors.Is(err, storage.ErrNotFound), errors.Is(err, storage.ErrWriterMismatch), errors.Is(err, storage.ErrEnvironmentMismatch), errors.Is(err, storage.ErrConflict):
		return nil, status.Error(codes.FailedPrecondition, "no matching sealed native journal")
	default:
		slog.ErrorContext(ctx, "transfer sealed native journal", "session_id", id, "error", err)
		return nil, status.Error(codes.Unavailable, "journal transfer unavailable")
	}
}

type SamplerJournalRetention struct {
	ingresspb.UnimplementedSamplerJournalRetentionServiceServer
	History        *storage.Store
	RequestTimeout time.Duration
	AllowProtect   bool
}

func samplerJournal(ctx context.Context, binding *ingresspb.SamplerJournalBinding) (storage.SamplerJournal, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return storage.SamplerJournal{}, err
	}
	service, ok := admission.(auth.ServiceAdmission)
	if !ok {
		return storage.SamplerJournal{}, status.Error(codes.PermissionDenied, "journal maintenance requires a direct Sampler service call")
	}
	id, err := uuid.Parse(binding.GetSessionId())
	if err != nil || id.String() != binding.GetSessionId() {
		return storage.SamplerJournal{}, status.Error(codes.InvalidArgument, "the Session ID must be a canonical UUID")
	}
	identity, executor := binding.GetExecutionIdentity(), binding.GetExecutor()
	return storage.SamplerJournal{
		SessionID: id,
		Writer:    storage.ServiceWriter{SPIFFEID: service.Caller.SPIFFEID},
		Source:    binding.GetSourceId(),
		Identity:  storage.Identity{Name: identity.GetName(), UID: identity.GetUid()},
		Executor:  storage.Environment{Name: executor.GetName(), UID: executor.GetUid()},
	}, nil
}

func maintenanceError(ctx context.Context, id uuid.UUID, err error) error {
	switch {
	case errors.Is(err, storage.ErrInvalidArgument):
		return status.Error(codes.InvalidArgument, "invalid Sampler journal binding or digest page")
	case errors.Is(err, storage.ErrWriterMismatch), errors.Is(err, storage.ErrNotFound):
		return status.Error(codes.PermissionDenied, "no matching retained Sampler journal")
	case errors.Is(err, storage.ErrConflict):
		return status.Error(codes.FailedPrecondition, err.Error())
	default:
		slog.WarnContext(ctx, "Sampler journal maintenance failed", "session_id", id, "error", err)
		return status.Error(codes.Unavailable, "History checkpoint unavailable")
	}
}

func protection(binding *ingresspb.SamplerJournalBinding, writer storage.ServiceWriter, p storage.Protection) *ingresspb.SamplerJournalProtection {
	return &ingresspb.SamplerJournalProtection{
		StoreId: p.StoreID.String(), WriterServiceUri: writer.SPIFFEID, Binding: binding,
		LastCursor: p.Cursor, Sealed: p.Seal != nil, ProtectedThrough: p.ProtectedThrough, SnapshotCursor: p.SnapshotCursor,
	}
}

func (s *SamplerJournalRetention) GetProtection(ctx context.Context, request *ingresspb.GetProtectionRequest) (*ingresspb.GetProtectionResponse, error) {
	binding := request.GetBinding()
	journal, err := samplerJournal(ctx, binding)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.RequestTimeout)
	defer cancel()
	p, err := s.History.SamplerJournalStatus(ctx, journal)
	if err != nil {
		return nil, maintenanceError(ctx, journal.SessionID, err)
	}
	return &ingresspb.GetProtectionResponse{Protection: protection(binding, journal.Writer, p)}, nil
}

func (s *SamplerJournalRetention) ProtectPrefix(ctx context.Context, req *ingresspb.ProtectPrefixRequest) (*ingresspb.ProtectPrefixResponse, error) {
	journal, err := samplerJournal(ctx, req.GetBinding())
	if err != nil {
		return nil, err
	}
	if !s.AllowProtect {
		return nil, status.Error(codes.FailedPrecondition, "new History prefix protection is disabled")
	}
	storeID, err := uuid.Parse(req.GetStoreId())
	if err != nil || storeID.String() != req.GetStoreId() {
		return nil, status.Error(codes.InvalidArgument, "the History store ID must be a canonical UUID")
	}
	ctx, cancel := context.WithTimeout(ctx, s.RequestTimeout)
	defer cancel()
	p, verified, err := s.History.ProtectPrefix(ctx, journal, storeID, req.GetAfter(), req.GetEntrySha256V1())
	if err != nil {
		return nil, maintenanceError(ctx, journal.SessionID, err)
	}
	return &ingresspb.ProtectPrefixResponse{
		Protection: protection(req.Binding, journal.Writer, p), After: req.After, VerifiedThrough: verified,
	}, nil
}
