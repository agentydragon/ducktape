package identitystore

import (
	"testing"

	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
)

// pinnedSpec is a binding spec the policy_binding_pins check accepts for a row without a subject Identity.
const pinnedSpec = `{"subject":{"namespace":"fixture","name":"agent"},"policySetRefs":[{"uid":"` + secondUID + `"}]}`

// rerunBackfill stores a row without a record proto, as an older writer did, and runs the backfill again.
func rerunBackfill(t *testing.T, kind PolicyKind, object string) (string, error) {
	t.Helper()
	url := integrationDatabase.Clone(t)
	if err := migrate.Run(t.Context(), url, Up); err != nil {
		t.Fatal(err)
	}
	db := postgres.Open(t, url)
	if err := exec(t, db, `INSERT INTO policy_object (kind, name, uid, revision, object) VALUES ($1, 'fixture', $2, 1, $3)`,
		kind, firstUID, object); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := BackfillRecords(t.Context(), tx); err != nil {
		_ = tx.Rollback()
		return url, err
	}
	return url, tx.Commit()
}

func TestRecordBackfillKeepsWhatServingReads(t *testing.T) {
	url, err := rerunBackfill(t, Binding, `{
		"apiVersion": "agentplane.allegedly.works/v1alpha1", "kind": "PolicyBinding",
		"metadata": {
			"name": "fixture", "generateName": "fixture-", "namespace": "fixture", "uid": "`+firstUID+`",
			"generation": 2, "creationTimestamp": "2026-01-02T03:04:05Z",
			"labels": {"fixture.test/label": "kept"},
			"annotations": {"agentplane.allegedly.works/idempotency-key": "retry", "agentplane.allegedly.works/request-digest": "digest"},
			"ownerReferences": [{"apiVersion": "fixture.test/v1", "kind": "Owner", "name": "owner", "uid": "`+secondUID+`",
				"controller": true, "blockOwnerDeletion": true}]
		},
		"spec": `+pinnedSpec+`,
		"status": {"conditions": [{"type": "EnvironmentReady", "status": "True", "observedGeneration": 2,
			"lastTransitionTime": "2026-01-02T03:04:05Z", "reason": "Applied", "message": ""}]}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	var stored []byte
	if err := postgres.Open(t, url).QueryRowContext(t.Context(), `SELECT record FROM policy_object WHERE uid = $1`, firstUID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	got := &recordspb.PolicyBinding{}
	if err := proto.Unmarshal(stored, got); err != nil {
		t.Fatal(err)
	}
	want := &recordspb.PolicyBinding{}
	if err := prototext.Unmarshal([]byte(`
		generation: 2
		labels { key: "fixture.test/label" value: "kept" }
		owner_references { api_version: "fixture.test/v1" kind: "Owner" name: "owner" uid: "`+secondUID+`" controller: true }
		spec {
			subject { namespace: "fixture" name: "agent" }
			policy_set_refs { uid: "`+secondUID+`" }
		}
		status { conditions { type: "EnvironmentReady" status: "True" observed_generation: 2
			last_transition_time { seconds: 1767323045 } reason: "Applied" } }
		grant { idempotency_key: "retry" request_digest: "digest" }
	`), want); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got, want) {
		t.Fatalf("record = %v, want %v", prototext.Format(got), prototext.Format(want))
	}
}

// A stored fact the record cannot carry fails startup instead of being dropped.
func TestRecordBackfillRefusesUnstoredFields(t *testing.T) {
	for name, row := range map[string]struct {
		kind   PolicyKind
		object string
	}{
		"finalizer":          {Set, `{"metadata": {"finalizers": ["fixture.test/hold"]}, "spec": {}}`},
		"set label":          {Set, `{"metadata": {"labels": {"fixture.test/label": "x"}}, "spec": {}}`},
		"set status":         {Set, `{"metadata": {}, "spec": {}, "status": {}}`},
		"other annotation":   {Binding, `{"metadata": {"annotations": {"fixture.test/note": "x"}}, "spec": ` + pinnedSpec + `}`},
		"partial grant":      {Binding, `{"metadata": {"annotations": {"agentplane.allegedly.works/idempotency-key": "retry"}}, "spec": ` + pinnedSpec + `}`},
		"unknown spec field": {Credential, `{"metadata": {}, "spec": {"fixture": true}}`},
		"retired kind":       {RoleSet, `{"metadata": {}, "spec": {}}`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := rerunBackfill(t, row.kind, row.object); err == nil {
				t.Fatal("backfilled")
			}
		})
	}
}
