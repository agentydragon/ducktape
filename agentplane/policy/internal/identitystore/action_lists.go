package identitystore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/proto"
)

var actionLists = goose.NewGoMigration(46, &goose.GoFunc{RunTx: backfillActionLists}, nil)

// Run after all writers store both formats. This small catalog fits in one
// transaction. Keep reads available and exclude inserts and edits throughout.
func backfillActionLists(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "LOCK TABLE policy_object IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return err
	}
	rows, err := sqlcdb.New(tx).Policies(ctx, string(Set))
	if err != nil {
		return err
	}
	for _, row := range rows {
		var set recordspb.PolicySet
		if err := proto.Unmarshal(row.Record, &set); err != nil {
			return fmt.Errorf("decode PolicySet %s: %w", row.UID, err)
		}
		before := proto.CloneOf(&set)
		for _, rule := range set.GetSpec().GetGrants() {
			policy := rule.GetAutoApprove()
			if policy == nil {
				continue
			}
			if err := grants.CompleteActionLists(policy); err != nil {
				return fmt.Errorf("convert PolicySet %s: %w", row.UID, err)
			}
			// Re-read both maps and compare every key and ordered list.
			if err := grants.CheckAction(policy); err != nil {
				return fmt.Errorf("check PolicySet %s: %w", row.UID, err)
			}
		}
		if proto.Equal(&set, before) {
			continue
		}
		wire, err := proto.Marshal(&set)
		if err != nil {
			return err
		}
		var saved []byte
		if err := tx.QueryRowContext(ctx, "UPDATE policy_object SET record = $1 WHERE uid = $2 RETURNING record", wire, row.UID).Scan(&saved); err != nil {
			return err
		}
		var check recordspb.PolicySet
		if err := proto.Unmarshal(saved, &check); err != nil || !proto.Equal(&set, &check) {
			return fmt.Errorf("PolicySet %s changed on round trip", row.UID)
		}
	}
	return nil
}
