package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

// sessionIdentityUIDs rewrites the Session configurations that name their execution Identity, and the History pins
// beside them, to name it by UID alone, as CreateSession stores it. The Sampler compares a configuration's journal
// binding with its pin whole, so both change together, under the conversation and Session locks its writers take.
// A Session with a live owner may hold either in memory, so a later pass revisits it.
func sessionIdentityUIDs(page int) background.Batch[string] {
	return func(ctx context.Context, tx *sql.Tx, after *string) (background.Step[string], error) {
		var step background.Step[string]
		query, args := "SELECT id, configuration FROM sampler_session", []any{page}
		if after != nil {
			query, args = query+" WHERE id > $2", append(args, *after)
		}
		rows, err := tx.QueryContext(ctx, query+" ORDER BY id LIMIT $1", args...)
		if err != nil {
			return step, err
		}
		var named pq.StringArray
		for rows.Next() {
			var id string
			var configuration []byte
			if err := rows.Scan(&id, &configuration); err != nil {
				rows.Close()
				return step, err
			}
			step.Next = &id
			if _, changed, err := withIdentityUID(configuration); err != nil {
				rows.Close()
				return step, fmt.Errorf("Session %s configuration: %w", id, err)
			} else if changed {
				named = append(named, id)
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(named) == 0 {
			return step, err
		}

		var locked pq.StringArray
		if err := tx.QueryRowContext(ctx, `SELECT ARRAY(
			SELECT s.id FROM sampler_session s JOIN sampler_conversation c ON c.id = s.conversation_id
			WHERE s.id = ANY($1::varchar[]) AND (c.owner IS NULL OR c.lease_until <= clock_timestamp())
			FOR UPDATE OF c, s SKIP LOCKED)`, named).Scan(&locked); err != nil {
			return step, err
		}
		// A separate statement sees a pin committed just before the Session lock. Leave a Session whose pin is
		// locked for a later pass.
		var pinned, pins pq.StringArray
		if err := tx.QueryRowContext(ctx, `SELECT
			ARRAY(SELECT session_id FROM sampler_journal_protection WHERE session_id = ANY($1::varchar[])),
			ARRAY(SELECT session_id FROM sampler_journal_protection WHERE session_id = ANY($1::varchar[]) FOR UPDATE SKIP LOCKED)`,
			locked).Scan(&pinned, &pins); err != nil {
			return step, err
		}
		busy := make(map[string]bool, len(pinned))
		for _, id := range pinned {
			busy[id] = true
		}
		for _, id := range pins {
			delete(busy, id)
		}
		step.Skipped = int64(len(named) - len(locked) + len(busy))
		for _, id := range locked {
			if busy[id] {
				continue
			}
			if err := rewriteIdentityUID(ctx, tx, id); err != nil {
				return step, fmt.Errorf("Session %s: %w", id, err)
			}
			step.Rows++
		}
		return step, nil
	}
}

// rewriteIdentityUID rewrites one locked Session's configuration and pin from their current values.
func rewriteIdentityUID(ctx context.Context, tx *sql.Tx, id string) error {
	var configuration, binding []byte
	if err := tx.QueryRowContext(ctx, `SELECT s.configuration, p.binding FROM sampler_session s
		LEFT JOIN sampler_journal_protection p ON p.session_id = s.id WHERE s.id = $1`, id).Scan(&configuration, &binding); err != nil {
		return err
	}
	configuration, _, err := withIdentityUID(configuration)
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sampler_session SET configuration = $2 WHERE id = $1", id, configuration); err != nil {
		return err
	}
	if binding == nil {
		return nil
	}
	pin := &ingresspb.SamplerJournalBinding{}
	if err := proto.Unmarshal(binding, pin); err != nil {
		return fmt.Errorf("History pin: %w", err)
	}
	if !namedBesideUID(pin.GetExecutionIdentity()) {
		return nil
	}
	pin.ExecutionIdentity = &identitypb.Identity{Uid: pin.GetExecutionIdentity().GetUid()}
	binding, err = proto.MarshalOptions{Deterministic: true}.Marshal(pin)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE sampler_journal_protection SET binding = $2 WHERE session_id = $1", id, binding)
	return err
}

// withIdentityUID returns a configuration that names its execution Identity by UID alone, and whether that changed it.
// A configuration without the Identity's UID stays as it is: the Sampler refuses it either way.
func withIdentityUID(wire []byte) ([]byte, bool, error) {
	configuration := &sessionconfig.Configuration{}
	if err := proto.Unmarshal(wire, configuration); err != nil {
		return nil, false, err
	}
	if !namedBesideUID(configuration.GetExecutionIdentity()) {
		return wire, false, nil
	}
	configuration.ExecutionIdentity = &identitypb.Identity{Uid: configuration.GetExecutionIdentity().GetUid()}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(configuration)
	return wire, true, err
}

func namedBesideUID(identity *identitypb.Identity) bool {
	return identity.GetUid() != "" && identity.GetName() != ""
}
