package codemetrics

import (
	"context"
	"fmt"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
)

type databaseError string

func (e databaseError) Error() string    { return "private database detail" }
func (e databaseError) SQLState() string { return string(e) }

func TestTransactionOutcomeUsesBoundedLabels(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "ok"},
		{databaseError("40P01"), "40P01"},
		{databaseError("40001"), "40001"},
		{databaseError("40003"), "sql_transaction_rollback"},
		{databaseError("23505"), "sql_other"},
		{databaseError("private-data"), "sql_other"},
		{lease.ErrLost, "lease_lost"},
		{context.Canceled, "cancelled"},
	} {
		err := tc.err
		if err != nil {
			err = fmt.Errorf("commit failed: %w", err)
		}
		if got := transactionOutcome(err); got != tc.want {
			t.Errorf("outcome = %q, want %q", got, tc.want)
		}
	}
	if IsTransaction("sampler.code_mode_private_session") {
		t.Fatal("dynamic name accepted as a label")
	}
}
