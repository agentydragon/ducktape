package historyexport

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ProtectedJournalRange points to the History database and Session binding
// that own the reclaimed local prefix through Through.
type ProtectedJournalRange struct {
	Destination string
	StoreID     string
	WriterURI   string
	Binding     *ingresspb.SamplerJournalBinding
	Through     uint64
}

type ProtectedJournalReader struct {
	destination string
	conn        *grpc.ClientConn
	client      ingresspb.SamplerJournalRetentionClient
}

// OpenProtectedJournalReader uses the verified direct Sampler service SVID.
// The channel connects on demand, so local-tail reads do not depend on it.
func OpenProtectedJournalReader(target string, tls *peertls.ClientTLS, timeout time.Duration) (*ProtectedJournalReader, error) {
	conn, err := OpenJournalMaintenanceConn(target, "", tls, timeout)
	if err != nil {
		return nil, err
	}
	return &ProtectedJournalReader{destination: target, conn: conn, client: ingresspb.NewSamplerJournalRetentionClient(conn)}, nil
}

func (r *ProtectedJournalReader) Close() error { return r.conn.Close() }

func (r *ProtectedJournalReader) Read(ctx context.Context, page *ProtectedJournalRange, after uint64, limit int) ([]*eventlogpb.EventEntry, error) {
	if r == nil || r.destination != page.Destination {
		return nil, status.Errorf(codes.Unavailable, "bound History destination unavailable for reclaimed cursors %d–%d", after+1, page.Through)
	}
	if page.WriterURI != peertls.CentralSamplerURI {
		return nil, status.Errorf(codes.DataLoss, "invalid History writer binding for reclaimed cursors %d–%d", after+1, page.Through)
	}
	limit = min(limit, eventblock.MaxEntries)
	response, err := r.client.ReadProtectedJournal(ctx, &ingresspb.ReadProtectedJournalRequest{
		Binding: page.Binding, StoreId: page.StoreID, After: after, Through: page.Through, MaxEntries: uint32(limit),
	}, grpc.MaxCallRecvMsgSize(eventblock.MaxBytes+(64<<10)))
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		switch status.Code(err) {
		case codes.DataLoss, codes.InvalidArgument, codes.PermissionDenied, codes.FailedPrecondition:
			return nil, status.Errorf(codes.DataLoss, "bound History could not serve reclaimed cursors %d–%d: %s", after+1, page.Through, status.Convert(err).Message())
		default:
			return nil, status.Errorf(codes.Unavailable, "History read unavailable for reclaimed cursors %d–%d", after+1, page.Through)
		}
	}
	entries := response.GetEntries()
	if len(entries) == 0 || len(entries) > limit || uint64(len(entries)) > page.Through-after {
		return nil, status.Errorf(codes.DataLoss, "invalid History page length for reclaimed cursors %d–%d", after+1, page.Through)
	}
	for i, entry := range entries {
		cursor := after + uint64(i) + 1
		if entry.GetCursor() != cursor || entry.GetEvent() == nil ||
			entry.GetOrigin().GetSourceId() != page.Binding.GetSourceId() || entry.GetOrigin().GetSequence() != cursor {
			return nil, status.Errorf(codes.DataLoss, "invalid History entry at reclaimed cursor %d", cursor)
		}
	}
	return entries, nil
}
