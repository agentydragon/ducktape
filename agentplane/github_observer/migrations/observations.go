package migrations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/lib/pq"
)

// Only these fixed identifiers enter the queries. The cursor contains
// the primary key in column order, never the physical row address.
type observationTable struct {
	name string
	key  string
}

// Keep each current table before its subscription snapshots. The Runner
// completes one job before starting the next. SnapshotCommit and SnapshotPR
// copy the current proto; a new subscription's random UUID can sort behind
// the snapshot cursor, so current rows must already be repaired by then.
var observationTables = []observationTable{
	{"github_commit_current", "app_id,installation_id,repository_id,head_sha,event,entity_key"},
	{"github_commit_event", "sequence"},
	{"github_commit_subscription_snapshot", "subscription_id,sequence"},
	{"github_pr_state_current", "app_id,installation_id,repository_id,pull_request_number,event,entity_id"},
	{"github_pr_state_event", "sequence"},
	{"github_pr_state_subscription_snapshot", "subscription_id,sequence"},
	{"github_mergeability_event", "sequence"},
	{"github_comment_event", "sequence"},
	{"github_delivery_work", "delivery_position"},
}

func (table observationTable) migrationName() string { return table.name + "_proto" }

func (table observationTable) catchUpName() string { return table.migrationName() + "_catchup" }

func enqueueObservations(name func(observationTable) string) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		for _, table := range observationTables {
			if err := Background.Enqueue(name(table))(ctx, tx); err != nil {
				return err
			}
		}
		return nil
	}
}

// Page before filtering. PostgreSQL compares the parameters in the native
// primary-key types. The lateral lookup locks only pending tuples on this
// page. If a writer moved or locked a tuple, the Runner takes another pass.
func (table observationTable) batch(ctx context.Context, tx *sql.Tx, after *[]string) (background.Step[[]string], error) {
	var step background.Step[[]string]
	event, source, destination := "event", "payload_json", "payload_proto"
	switch table.name {
	case "github_delivery_work":
		event, source, destination = "'work'", "projection", "projection_proto"
	case "github_comment_event":
		source = "payload"
	case "github_mergeability_event":
		event = "'mergeability'"
	}
	columns := strings.Split(table.key, ",")
	var where string
	var args []any
	if after != nil {
		if len(*after) != len(columns) {
			return step, fmt.Errorf("wrong cursor length for %s", table.name)
		}
		params := make([]string, len(columns))
		for i, value := range *after {
			params[i] = fmt.Sprintf("$%d", i+1)
			args = append(args, value)
		}
		where = "WHERE (" + table.key + ") > (" + strings.Join(params, ",") + ")"
	}
	query := fmt.Sprintf(`WITH page AS MATERIALIZED (
   SELECT %s, ctid AS address, %s IS NULL AND %s IS NOT NULL AS pending
   FROM %s %s ORDER BY %s LIMIT 128
 )
 SELECT ARRAY[%s::text], p.pending, l.address, l.kind, l.payload
 FROM page p LEFT JOIN LATERAL (
   SELECT t.ctid::text AS address, %s AS kind, %s AS payload
   FROM %s t WHERE p.pending AND t.ctid=p.address FOR UPDATE SKIP LOCKED
 ) l ON true ORDER BY %s`, table.key, destination, source, table.name, where, table.key,
		strings.Join(columns, "::text,"), event, source, table.name, table.key)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return step, err
	}
	defer rows.Close()
	var ids pq.StringArray
	var messages pq.ByteaArray
	for rows.Next() {
		var key []string
		var pending bool
		var id, kind sql.NullString
		var raw []byte
		if err := rows.Scan(pq.Array(&key), &pending, &id, &kind, &raw); err != nil {
			return step, err
		}
		step.Next = &key
		if !pending {
			continue
		}
		if !id.Valid {
			step.Skipped++
			continue
		}
		var wire []byte
		if kind.String == "work" {
			var work state.Projection
			if err := json.Unmarshal(raw, &work); err != nil {
				return step, err
			}
			wire, err = work.Encode()
		} else {
			wire, err = storagecodec.MigrateObservation(kind.String, raw)
		}
		if err != nil {
			return step, err
		}
		ids = append(ids, id.String)
		messages = append(messages, wire)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return step, err
	}
	if len(ids) == 0 {
		return step, nil
	}
	// These addresses are locked and used only within this transaction.
	result, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s t SET %s=b.wire
 FROM unnest($1::text[], $2::bytea[]) AS b(id,wire) WHERE t.ctid=b.id::tid`, table.name, destination), ids, messages)
	if err != nil {
		return step, err
	}
	step.Rows, err = result.RowsAffected()
	return step, err
}
