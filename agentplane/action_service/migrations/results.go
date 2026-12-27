package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

const resultJob = "action_result_json"

var resultTypes = sync.OnceValues(historicalTypes)

// Decode with the historical schema. Equality after parsing the JSON also
// catches unknown fields nested anywhere in the message that JSON would omit.
func resultJSON(data []byte, field string) ([]byte, error) {
	types, err := resultTypes()
	if err != nil {
		return nil, err
	}
	var envelope anypb.Any
	if err := proto.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.ProtoReflect().GetUnknown()) != 0 {
		return nil, errors.New("unknown fields on result envelope")
	}
	msg, err := anypb.UnmarshalNew(&envelope, proto.UnmarshalOptions{Resolver: types})
	if err != nil {
		return nil, err
	}
	body, err := protojson.MarshalOptions{UseProtoNames: true, Resolver: types}.Marshal(msg)
	if err != nil {
		return nil, err
	}
	check := msg.ProtoReflect().New().Interface()
	if err := (protojson.UnmarshalOptions{Resolver: types}).Unmarshal(body, check); err != nil || !proto.Equal(msg, check) {
		return nil, fmt.Errorf("%s does not round trip through JSON", envelope.MessageName())
	}
	if field == "" {
		return body, nil
	}
	return json.Marshal(map[string]json.RawMessage{field: body})
}

// Page by primary key before filtering. Keep locked rows visible to the
// outer join so the runner knows to make another pass.
func convertResults(ctx context.Context, tx *sql.Tx, after *string) (background.Step[string], error) {
	var step background.Step[string]
	rows, err := tx.QueryContext(ctx, `WITH page AS MATERIALIZED (
		SELECT id, result_proto IS NOT NULL AS pending FROM action_execution
		WHERE $1::uuid IS NULL OR id > $1 ORDER BY id LIMIT 64
	), locked AS (
		SELECT e.id, e.result_proto, e.result_field FROM page p
		JOIN action_execution e ON e.id = p.id WHERE p.pending
		FOR UPDATE OF e SKIP LOCKED
	)
	SELECT p.id, p.pending, l.result_proto, COALESCE(l.result_field, '')
	FROM page p LEFT JOIN locked l USING (id) ORDER BY p.id`, after)
	if err != nil {
		return step, err
	}
	defer rows.Close()
	var updates []struct{ id, document string }
	for rows.Next() {
		var id, field string
		var pending bool
		var data []byte
		if err := rows.Scan(&id, &pending, &data, &field); err != nil {
			return step, err
		}
		step.Next = &id
		if !pending {
			continue
		}
		if data == nil {
			step.Skipped++
			continue
		}
		document, err := resultJSON(data, field)
		if err != nil {
			return step, fmt.Errorf("convert execution %s: %w", id, err)
		}
		updates = append(updates, struct{ id, document string }{id, string(document)})
	}
	if err := rows.Err(); err != nil {
		return step, err
	}
	for _, u := range updates {
		if _, err := tx.ExecContext(ctx, `UPDATE action_execution
			SET result = $2::text::json, result_proto = NULL, result_field = NULL
			WHERE id = $1`, u.id, u.document); err != nil {
			return step, err
		}
		step.Rows++
	}
	return step, nil
}
