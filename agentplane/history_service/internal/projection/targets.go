package projection

import (
	"context"
	"log/slog"

	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/executorhistory"
	"github.com/google/uuid"
)

func (p *Projector) requestedEnvironments(ctx context.Context, sessionID uuid.UUID, entries []*eventlogpb.EventEntry) ([]uuid.UUID, error) {
	var environments []uuid.UUID
	for _, entry := range entries {
		record := entry.GetEvent().GetBoundaryRecord()
		uid := executorhistory.RequestedEnvironment(record)
		if executorhistory.IsToolDispatch(record) && record.GetFragmentCount() > 0 && record.GetFragmentIndex() == record.GetFragmentCount()-1 {
			payload, err := p.toolRequestPayload(ctx, sessionID, entry)
			if err != nil {
				return nil, err
			}
			if payload != nil {
				uid = executorhistory.ProcessToolEnvironment(payload)
			}
		}
		if uid != uuid.Nil {
			environments = append(environments, uid)
		}
	}
	return environments, nil
}

// A Sampler intent writes adjacent fragments. At its last fragment, read any
// preceding fragments from retained History even if the checkpoint passed them.
func (p *Projector) toolRequestPayload(ctx context.Context, sessionID uuid.UUID, last *eventlogpb.EventEntry) ([]byte, error) {
	record := last.GetEvent().GetBoundaryRecord()
	if record.GetFragmentIndex() == 0 {
		return record.GetPayload(), nil
	}
	count, cursor := uint64(record.GetFragmentCount()), last.GetCursor()
	if count > cursor || record.GetRecordId() == "" {
		slog.WarnContext(ctx, "Invalid Sampler tool request fragment metadata",
			"session_id", sessionID, "last_cursor", cursor, "record_id", record.GetRecordId(), "fragment_count", count)
		return nil, nil
	}
	var payload []byte
	for after := cursor - count; after < cursor-1; {
		page, err := p.History.ReadPage(ctx, sessionID, after, min(p.PageSize, int(cursor-1-after)))
		if err != nil {
			return nil, err
		}
		if len(page.GetEntries()) == 0 {
			slog.WarnContext(ctx, "Missing Sampler tool request fragment",
				"session_id", sessionID, "last_cursor", cursor, "record_id", record.GetRecordId(), "expected_cursor", after+1)
			return nil, nil
		}
		for _, entry := range page.GetEntries() {
			part := entry.GetEvent().GetBoundaryRecord()
			if entry.GetCursor() != after+1 || entry.GetCursor() >= cursor ||
				entry.GetOrigin().GetSourceId() != last.GetOrigin().GetSourceId() ||
				part.GetRecordId() != record.GetRecordId() || part.GetCorrelationId() != record.GetCorrelationId() ||
				part.GetFragmentCount() != record.GetFragmentCount() || uint64(part.GetFragmentIndex()) != after-(cursor-count) ||
				!executorhistory.IsToolDispatch(part) {
				slog.WarnContext(ctx, "Mismatched Sampler tool request fragment",
					"session_id", sessionID, "last_cursor", cursor, "record_id", record.GetRecordId(),
					"expected_cursor", after+1, "actual_cursor", entry.GetCursor())
				return nil, nil
			}
			payload = append(payload, part.GetPayload()...)
			after++
		}
	}
	return append(payload, record.GetPayload()...), nil
}
