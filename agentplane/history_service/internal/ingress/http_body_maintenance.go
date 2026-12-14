package ingress

import (
	"context"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
)

// HTTPBodyMaintenance checks retained provenance under the Sampler's own
// service grant. It has no Push method and never acts as the recorded Identity.
type HTTPBodyMaintenance struct {
	ingresspb.UnimplementedHTTPBodyMaintenanceServer
	History        *storage.Store
	RequestTimeout time.Duration
}

func (s *HTTPBodyMaintenance) GetHTTPBodyHandoff(ctx context.Context, req *ingresspb.GetHTTPBodyHandoffRequest) (*ingresspb.GetHTTPBodyHandoffResponse, error) {
	journal, err := samplerJournal(ctx, &ingresspb.SamplerJournalBinding{
		SessionId: req.GetSessionId(), SourceId: req.GetSourceId(), ExecutionIdentity: req.GetExecutionIdentity(), Executor: req.GetExecutor(),
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.RequestTimeout)
	defer cancel()
	checkpoint, err := s.History.SamplerJournalStatus(ctx, journal)
	if err != nil {
		return nil, maintenanceError(ctx, journal.SessionID, err)
	}
	return &ingresspb.GetHTTPBodyHandoffResponse{Acknowledgement: &ingresspb.Acknowledgement{
		Cursor: checkpoint.Cursor, Sealed: checkpoint.Seal != nil, HttpBodyHandoff: true,
	}}, nil
}
