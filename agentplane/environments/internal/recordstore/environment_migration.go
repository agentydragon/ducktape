package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/createintent"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/sqlcdb"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// Migrate the small live inventory, never a history of past Environments.
// Lock each parent before reading its object. Close the cursor before issuing
// writes on the transaction's connection.
func backfillEnvironments(ctx context.Context, tx *sql.Tx) error {
	q := sqlcdb.New(tx)
	rows, err := q.LockUnprojectedEnvironments(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var s sandboxapi.Sandbox
		if err := json.Unmarshal(row.Object, &s); err != nil {
			return fmt.Errorf("environment %s: %w", row.UID, err)
		}
		if string(s.UID) != row.UID {
			return fmt.Errorf("environment %s: inconsistent stored UID", row.UID)
		}
		if err := projectEnvironment(ctx, q, &s); err != nil {
			return fmt.Errorf("project environment %s: %w", s.UID, err)
		}
		if err := projectReceipt(ctx, q, &s); err != nil {
			return fmt.Errorf("project receipt %s: %w", s.UID, err)
		}
	}
	return nil
}

// Only current service receipts with an exact initial Identity pin can
// authorize retries. Leave unrecognized legacy receipts on their original row.
func projectReceipt(ctx context.Context, q *sqlcdb.Queries, s *sandboxapi.Sandbox) error {
	raw := s.Annotations[sandboxapi.CreateIntentAnnotation]
	if raw == "" {
		return nil
	}
	r, request := createintent.Decode(raw)
	if r == nil || r.Actor.ServiceSPIFFEID == "" {
		return nil
	}
	identity, err := uuid.Parse(r.IdentityUID)
	if err != nil || identity.String() != r.IdentityUID {
		return nil
	}
	binary, err := proto.Marshal(request)
	if err != nil {
		return err
	}
	return q.ProjectCreateReceipt(ctx, sqlcdb.ProjectCreateReceiptParams{
		EnvironmentUID: string(s.UID), CreatorSpiffeID: r.Actor.ServiceSPIFFEID, InitialIdentityUID: r.IdentityUID, RequestProto: binary,
	})
}
