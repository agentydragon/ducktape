package migrations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

type placementSource struct {
	page   string
	update string
	decode func([]byte) (proto.Message, *sessionpb.Attached, error)
}

var feedPlacement = placementSource{
	page: `SELECT id, feed_state, environment_uid FROM session_history
		WHERE ($1::uuid IS NULL OR id > $1) ORDER BY id LIMIT $2 FOR UPDATE`,
	update: "UPDATE session_history SET feed_state = $2 WHERE id = $1",
	decode: func(data []byte) (proto.Message, *sessionpb.Attached, error) {
		var feed historypb.SessionFeedState
		err := proto.Unmarshal(data, &feed)
		return &feed, feed.GetAttached(), err
	},
}

// A summary can lag a handoff. Use its own placement, never the current feed's.
var summaryPlacement = placementSource{
	page: `SELECT thread_id, attached, NULL::text FROM thread_history_summary
		WHERE ($1::uuid IS NULL OR thread_id > $1) ORDER BY thread_id LIMIT $2 FOR UPDATE`,
	update: "UPDATE thread_history_summary SET attached = $2 WHERE thread_id = $1",
	decode: func(data []byte) (proto.Message, *sessionpb.Attached, error) {
		var attached sessionpb.Attached
		err := proto.Unmarshal(data, &attached)
		return &attached, &attached, err
	},
}

// Lock the page until the rewrites commit. A concurrent fold or handoff
// waits, or the runner retries the whole transaction on lock timeout.
func placementBatch(source placementSource, page int) background.Batch[uuid.UUID] {
	return func(ctx context.Context, tx *sql.Tx, after *uuid.UUID) (background.Step[uuid.UUID], error) {
		var step background.Step[uuid.UUID]
		rows, err := tx.QueryContext(ctx, source.page, after, page)
		if err != nil {
			return step, err
		}
		defer rows.Close()
		type change struct {
			id   uuid.UUID
			data []byte
		}
		var updates []change
		for rows.Next() {
			var id uuid.UUID
			var data []byte
			var pin sql.NullString
			if err := rows.Scan(&id, &data, &pin); err != nil {
				return step, err
			}
			step.Next = &id
			if data == nil {
				continue
			}
			msg, attached, err := source.decode(data)
			if err != nil {
				return step, errors.New("invalid History snapshot")
			}
			p := attached.GetSpec().GetPlacement()
			if p == nil {
				continue
			}
			uid := sessionplacement.TargetUID(p)
			if !canonicaluuid.Valid(uid) || (pin.Valid && pin.String != uid) {
				return step, errors.New("invalid or inconsistent History placement")
			}
			if p.GetEnvironmentHosted().GetEnvironmentUid() != "" || p.GetCentralSamplerV1().GetExecutorEnvironmentUid() != "" {
				continue
			}
			if !sessionplacement.SetTargetUID(p, uid) {
				return step, errors.New("cannot convert History placement")
			}
			encoded, err := proto.Marshal(msg)
			if err != nil {
				return step, err
			}
			updates = append(updates, change{id, encoded})
		}
		if err := rows.Err(); err != nil {
			return step, err
		}
		for _, u := range updates {
			if _, err := tx.ExecContext(ctx, source.update, u.id, u.data); err != nil {
				return step, err
			}
			step.Rows++
		}
		return step, nil
	}
}
