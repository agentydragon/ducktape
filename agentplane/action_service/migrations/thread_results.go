package migrations

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"reflect"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionresult"
	"github.com/agentydragon/ducktape/agentplane/thread_service/api/threads/threadspb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// ThreadResultCounts never includes payloads or parser errors containing authored text.
type ThreadResultCounts struct {
	Verified   int
	Unverified int
}

// AuditThreadResults streams the legacy replies from a single read-only snapshot.
// The four methods return whole RPC responses. Unknown methods are counted separately.
func AuditThreadResults(ctx context.Context, db *sql.DB) (map[string]ThreadResultCounts, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT r.action_name, e.result
		FROM action_execution e JOIN action_request r ON r.id=e.request_id
		WHERE r.action_group='threads' AND e.result IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]ThreadResultCounts)
	for rows.Next() {
		var method string
		var raw []byte
		if err := rows.Scan(&method, &raw); err != nil {
			return nil, err
		}
		message := threadResponse(method)
		if message == nil {
			method = "unknown"
		}
		count := counts[method]
		if verifiedReply(raw, message) != nil {
			count.Verified++
		} else {
			count.Unverified++
		}
		counts[method] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return counts, nil
}

func threadResponse(method string) proto.Message {
	switch method {
	case "read_thread":
		return &threadspb.ReadThreadResponse{}
	case "read_message":
		return &threadspb.ReadThreadMessageResponse{}
	case "post_message":
		return &threadspb.PostThreadMessageResponse{}
	case "edit_message":
		return &threadspb.EditThreadMessageResponse{}
	default:
		return nil
	}
}

// Strict protobuf parsing rejects duplicate keys and unknown fields. Check the
// presented result too: protobuf equality alone misses renamed or omitted keys.
func verifiedReply(raw []byte, message proto.Message) []byte {
	if message == nil || protojson.Unmarshal(raw, message) != nil {
		return nil
	}
	wire, err := (actionresult.RPCResult{Message: message}).Binary()
	if err != nil {
		return nil
	}
	rendered, err := actionresult.RenderRPCResult(wire, "")
	if err != nil {
		return nil
	}
	var before, after any
	decode := func(input []byte, dest *any) bool {
		decoder := json.NewDecoder(bytes.NewReader(input))
		decoder.UseNumber()
		return decoder.Decode(dest) == nil
	}
	if decode(raw, &before) && decode(rendered, &after) && reflect.DeepEqual(before, after) {
		return wire
	}
	return nil
}
