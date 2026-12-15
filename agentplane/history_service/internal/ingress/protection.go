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

type SamplerJournalRetention struct {
	ingresspb.UnimplementedSamplerJournalRetentionServer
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
		Executor:  storage.Sandbox{Namespace: executor.GetNamespace(), Name: executor.GetName(), UID: executor.GetUid()},
	}, nil
}

func maintenanceError(ctx context.Context, id uuid.UUID, err error) error {
	switch {
	case errors.Is(err, storage.ErrInvalidArgument):
		return status.Error(codes.InvalidArgument, "invalid Sampler journal binding or page")
	case errors.Is(err, storage.ErrWriterMismatch), errors.Is(err, storage.ErrNotFound):
		return status.Error(codes.PermissionDenied, "no matching retained Sampler journal")
	case errors.Is(err, storage.ErrJournalDataLoss):
		return status.Error(codes.DataLoss, err.Error())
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
		LastCursor: p.Cursor, Sealed: p.Seal != nil, ProtectedThrough: p.ProtectedThrough,
	}
}

func (s *SamplerJournalRetention) GetProtection(ctx context.Context, binding *ingresspb.SamplerJournalBinding) (*ingresspb.SamplerJournalProtection, error) {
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
	return protection(binding, journal.Writer, p), nil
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

func (s *SamplerJournalRetention) ReadProtectedJournal(ctx context.Context, req *ingresspb.ReadProtectedJournalRequest) (*ingresspb.ReadProtectedJournalResponse, error) {
	journal, err := samplerJournal(ctx, req.GetBinding())
	if err != nil {
		return nil, err
	}
	storeID, err := uuid.Parse(req.GetStoreId())
	if err != nil || storeID.String() != req.GetStoreId() {
		return nil, status.Error(codes.InvalidArgument, "the History store ID must be a canonical UUID")
	}
	ctx, cancel := context.WithTimeout(ctx, s.RequestTimeout)
	defer cancel()
	entries, err := s.History.ReadProtectedJournal(ctx, journal, storeID, req.GetAfter(), req.GetThrough(), int(req.GetMaxEntries()))
	if err != nil {
		return nil, maintenanceError(ctx, journal.SessionID, err)
	}
	return &ingresspb.ReadProtectedJournalResponse{Entries: entries}, nil
}
