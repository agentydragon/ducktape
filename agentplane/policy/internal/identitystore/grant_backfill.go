package identitystore

import (
	"context"
	"database/sql"
	"fmt"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/proto"
)

var grantBackfill = goose.NewGoMigration(42, &goose.GoFunc{RunTx: backfillGrants}, nil)

// Only the representation changes. Preserve revision, generation, ownership,
// credential pins and the digest of the original (possibly since edited) request.
func backfillGrants(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT uid, record FROM policy_object WHERE kind = 'PolicySet' FOR UPDATE`)
	if err != nil {
		return err
	}
	defer rows.Close()
	updates := map[uuid.UUID][]byte{}
	for rows.Next() {
		var uid uuid.UUID
		var record []byte
		if err := rows.Scan(&uid, &record); err != nil {
			return err
		}
		var set recordspb.PolicySet
		if err := proto.Unmarshal(record, &set); err != nil {
			return fmt.Errorf("decode PolicySet %s: %w", uid, err)
		}
		if set.Spec == nil || len(set.Spec.ProtoReflect().GetUnknown()) == 0 {
			continue
		}
		var declaration resourcepb.PolicySetDeclaration
		if err := proto.Unmarshal(set.Spec.ProtoReflect().GetUnknown(), &declaration); err != nil {
			return err
		}
		if len(set.Spec.Grants) != 0 || len(declaration.ProtoReflect().GetUnknown()) != 0 || len(declaration.Rules) == 0 {
			return fmt.Errorf("unsupported PolicySet %s", uid)
		}
		set.Spec, err = grants.Compile(&declaration)
		if err != nil {
			return fmt.Errorf("convert PolicySet %s: %w", uid, err)
		}
		if updates[uid], err = proto.Marshal(&set); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for uid, record := range updates {
		if _, err := tx.ExecContext(ctx, `UPDATE policy_object SET record = $1 WHERE uid = $2`, record, uid); err != nil {
			return fmt.Errorf("rewrite PolicySet %s: %w", uid, err)
		}
	}
	return nil
}
