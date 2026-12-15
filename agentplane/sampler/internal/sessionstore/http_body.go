package sessionstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/httpbody"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
)

// attachHTTPBodies serves FollowEvents and History from the same local copy.
// Recovery and packing only read the immutable reference. After handoff the
// digest remains present and the payload is unavailable, including on replay.
func attachHTTPBodies(ctx context.Context, q journalQueryer, id string, entries []*eventlogpb.EventEntry) error {
	var references map[uint64]*eventpb.BoundaryRecord
	for _, entry := range entries {
		boundary := entry.GetEvent().GetBoundaryRecord()
		if len(boundary.GetHttpBodySha256()) != 0 {
			if references == nil {
				references = make(map[uint64]*eventpb.BoundaryRecord)
			}
			references[entry.GetCursor()] = boundary
		}
	}
	if len(references) == 0 {
		return nil
	}
	rows, err := q.QueryContext(ctx, `SELECT sequence,payload,payload_format,COALESCE(original_bytes,0) FROM sampler_http_body
		WHERE session_id=$1 AND sequence BETWEEN $2 AND $3`, id, entries[0].GetCursor(), entries[len(entries)-1].GetCursor())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var sequence uint64
		var stored []byte
		var format httpbody.Format
		var originalBytes int
		if err := rows.Scan(&sequence, &stored, &format, &originalBytes); err != nil {
			return err
		}
		boundary := references[sequence]
		payload, err := httpbody.Decode(stored, format, originalBytes)
		if err != nil {
			return fmt.Errorf("decode HTTP body at cursor %d: %w", sequence, err)
		}
		digest := sha256.Sum256(payload)
		if !bytes.Equal(boundary.GetHttpBodySha256(), digest[:]) {
			return fmt.Errorf("HTTP body digest mismatch at cursor %d", sequence)
		}
		boundary.Payload = payload
	}
	return rows.Err()
}

// AcknowledgeHTTPBodies deletes only pending fragments captured for this
// destination. Each batch commits independently. On interruption the next
// initial ACK retries the remaining prefix, even after a lost RPC response.
func (s *Store) AcknowledgeHTTPBodies(ctx context.Context, id, target string, through uint64) error {
	if target == "" || target != s.httpBodyReleaseTarget || through == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	for {
		result, err := s.db.ExecContext(ctx, `DELETE FROM sampler_http_body WHERE session_id=$1 AND destination=$2
			AND sequence IN (SELECT sequence FROM sampler_http_body
				WHERE session_id=$1 AND destination=$2 AND sequence<=$3 ORDER BY sequence LIMIT $4)`,
			id, target, through, s.httpBodyDeleteBatch)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil || n < int64(s.httpBodyDeleteBatch) {
			return err
		}
	}
}
