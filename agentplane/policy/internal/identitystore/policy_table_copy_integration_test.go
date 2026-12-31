package identitystore

import (
	"database/sql"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// policyTableRows returns every row of the per-kind tables as text, in order.
func policyTableRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	var rows []string
	postgres.Scan(t, db, func(r *sql.Rows) error {
		var row string
		err := r.Scan(&row)
		rows = append(rows, row)
		return err
	}, `SELECT 'policy_set' || r::text FROM policy_set r
		UNION ALL SELECT 'egress_credential' || r::text FROM egress_credential r
		UNION ALL SELECT 'policy_binding' || r::text FROM policy_binding r
		UNION ALL SELECT 'policy_binding_set' || r::text FROM policy_binding_set r
		UNION ALL SELECT 'policy_binding_condition' || r::text FROM policy_binding_condition r
		ORDER BY 1`)
	return rows
}

func TestMigrationsRebuildPolicyTablesFromPolicyObject(t *testing.T) {
	for _, version := range []int64{51, 53} {
		t.Run(fmt.Sprint(version), func(t *testing.T) { checkPolicyTableRebuild(t, version) })
	}
}

func checkPolicyTableRebuild(t *testing.T, version int64) {
	set := httpSet("test-set")
	credential := &PolicyRecord{Kind: Credential, Name: "test-credential", UID: uuid.New(), Proto: &recordspb.EgressCredential{
		Generation: 1, Spec: &policypb.EgressCredentialSpec{Description: "test credential"},
	}}
	binding := everyoneBinding("test-binding", set.UID, set.UID)
	binding.Proto.(*recordspb.PolicyBinding).Status = &resourcepb.Status{Conditions: []*resourcepb.Condition{{
		Type: "TestReady", Status: "True", Reason: "TestReason", ObservedGeneration: 1,
		LastTransitionTime: timestamppb.New(time.Unix(1, 0)),
	}}}
	db := seedBefore(t, version, set, credential, binding)
	want := policyTableRows(t, db)
	// What replicas from before migration 49 leave: rows of a record they deleted, a record they changed, and
	// records they created.
	postgres.Exec(t, db, "INSERT INTO policy_set (uid, name, revision, generation, spec) VALUES ($1, 'test-deleted', 1, 1, '')", uuid.New())
	postgres.Exec(t, db, "UPDATE egress_credential SET generation = 2")
	postgres.Exec(t, db, "DELETE FROM policy_binding")

	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if got := policyTableRows(t, db); !slices.Equal(got, want) {
		t.Fatalf("tables after the copy:\n%v\nwant:\n%v", got, want)
	}
	for _, write := range []string{
		"INSERT INTO policy_set (uid, name, revision, generation, spec) VALUES (gen_random_uuid(), 'test-set', 1, 1, '')",
		"UPDATE policy_binding SET identity_uid = gen_random_uuid(), all_identities = false",
		"UPDATE policy_binding_set SET set_uid = gen_random_uuid()",
		"DELETE FROM policy_set",
	} {
		postgres.RejectWrite(t, db, write)
	}
}
