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

var evaluatorBackfill = goose.NewGoMigration(43, &goose.GoFunc{RunTx: backfillEvaluators}, nil)

var grantBackfill = goose.NewGoMigration(42, &goose.GoFunc{RunTx: backfillGrants}, nil)

// Only the representation changes. Preserve revision, generation, ownership,
// credential pins and the digest of the original (possibly since edited) request.
func backfillGrants(ctx context.Context, tx *sql.Tx) error {
	return rewriteSets(ctx, tx, func(set *recordspb.PolicySet) (bool, error) {
		if set.Spec == nil || len(set.Spec.ProtoReflect().GetUnknown()) == 0 {
			return false, nil
		}
		var declaration resourcepb.PolicySetDeclaration
		if err := proto.Unmarshal(set.Spec.ProtoReflect().GetUnknown(), &declaration); err != nil {
			return false, err
		}
		if len(set.Spec.Grants) != 0 || len(declaration.ProtoReflect().GetUnknown()) != 0 || len(declaration.Rules) == 0 {
			return false, fmt.Errorf("unsupported PolicySet")
		}
		var err error
		set.Spec, err = grants.Compile(&declaration)
		if err != nil {
			return false, fmt.Errorf("convert PolicySet: %w", err)
		}
		return true, nil
	})
}

func backfillEvaluators(ctx context.Context, tx *sql.Tx) error {
	return rewriteSets(ctx, tx, func(set *recordspb.PolicySet) (bool, error) {
		changed := false
		for _, g := range set.GetSpec().GetGrants() {
			if a := g.GetAutoApprove(); a != nil {
				typed, err := grants.UpgradeAction(a)
				if err != nil {
					return false, err
				}
				if a.Evaluator == nil {
					g.Permission = &resourcepb.Grant_AutoApprove{AutoApprove: typed}
					changed = true
				}
			}
		}
		return changed, nil
	})
}

func rewriteSets(ctx context.Context, tx *sql.Tx, convert func(*recordspb.PolicySet) (bool, error)) error {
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
		changed, err := convert(&set)
		if err != nil {
			return fmt.Errorf("convert PolicySet %s: %w", uid, err)
		}
		if !changed {
			continue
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
