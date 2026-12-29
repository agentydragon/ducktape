package identitystore

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	postgresdb "github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	firstUID  = "00000000-0000-0000-0000-000000000001"
	secondUID = "00000000-0000-0000-0000-000000000002"
)

func openMigrated(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.Context(), integrationDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func exec(t *testing.T, db *sql.DB, query string, args ...any) error {
	t.Helper()
	_, err := db.ExecContext(t.Context(), query, args...)
	return err
}

func constraintViolation(t *testing.T, err error, code string) {
	t.Helper()
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) || string(pqErr.Code) != code {
		t.Fatalf("error = %v, want PostgreSQL code %s", err, code)
	}
}

func insertIdentity(t *testing.T, db *sql.DB, uid, name string, key any) error {
	t.Helper()
	digest := any(nil)
	if key != nil {
		digest = "digest"
	}
	return exec(t, db, `INSERT INTO identity (uid, name, description, idempotency_key, request_digest, revision, created_at)
		VALUES ($1, $2, 'test', $3, $4, 1, now())`, uid, name, key, digest)
}

func TestOpenMigratesAndServesConnections(t *testing.T) {
	store := openMigrated(t)
	if err := store.db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	var revision int64
	if err := store.db.QueryRowContext(t.Context(), `SELECT revision FROM identity_revision`).Scan(&revision); err != nil || revision != 0 {
		t.Fatalf("initial revision = %d, error %v", revision, err)
	}
}

func TestRetiredAccountCannotBeCreatedByAnOlderWriter(t *testing.T) {
	store := openMigrated(t)
	err := exec(t, store.db, `INSERT INTO policy_object (kind, name, uid, revision, record)
		VALUES ('ManagedServiceAccount', 'temporary', $1, 1, '')`, firstUID)
	constraintViolation(t, err, "23514")
}

func TestRetiredGrantBlocksIdentityDeletion(t *testing.T) {
	store := openMigrated(t)
	identity := create(t, store, "launcher")
	// Migration 38 must retain the old owner even on an Identity-owned row.
	message, err := legacyRecord(Binding, []byte(`{"metadata":{
		"labels":{"agentplane.allegedly.works/identity-uid":"`+identity.UID.String()+`"},
		"ownerReferences":[{"apiVersion":"agentplane.allegedly.works/v1alpha1","kind":"Sandbox","name":"target","uid":"`+firstUID+`"}]
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := proto.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.db, `INSERT INTO policy_object (kind, name, uid, revision, identity_uid, identity_owned, record)
		VALUES ('PolicyBinding', 'target.launcher', $1, 1, $2, true, $3)`, secondUID, identity.UID, wire)
	for _, preview := range []bool{true, false} {
		if _, err := store.Delete(t.Context(), identity.Name, identity.UID, preview); err == nil {
			t.Fatalf("accepted retired grant during Identity deletion (preview=%t)", preview)
		}
	}
	if _, err := store.Get(t.Context(), identity.Name); err != nil {
		t.Fatal(err)
	}
	var retained bool
	if err := store.db.QueryRowContext(t.Context(), `SELECT record = $1 FROM policy_object WHERE uid = $2`, wire, secondUID).Scan(&retained); err != nil || !retained {
		t.Fatalf("retired grant changed: retained=%v, err=%v", retained, err)
	}
}

func TestOpenAgainKeepsMigratedData(t *testing.T) {
	url := integrationDatabase.Clone(t)
	first, err := Open(t.Context(), url, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := insertIdentity(t, first.db, firstUID, "agent", nil); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Open(t.Context(), url, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	var count int
	if err := second.db.QueryRowContext(t.Context(), `SELECT count(*) FROM identity`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("identity rows after restart = %d, error %v", count, err)
	}
}

func TestIdentityNameIsUniqueAmongLiveRowsOnly(t *testing.T) {
	db := openMigrated(t).db
	if err := insertIdentity(t, db, firstUID, "agent", nil); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, insertIdentity(t, db, secondUID, "agent", nil), "23505")
	postgres.Exec(t, db, `UPDATE identity SET deleted_at = now() WHERE uid = $1`, firstUID)
	if err := insertIdentity(t, db, secondUID, "agent", nil); err != nil {
		t.Fatalf("successor of a tombstoned name: %v", err)
	}
}

func TestIdempotencyKeyIsUniqueAndNeedsDigest(t *testing.T) {
	db := openMigrated(t).db
	if err := insertIdentity(t, db, firstUID, "one", "key"); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, insertIdentity(t, db, secondUID, "two", "key"), "23505")
	constraintViolation(t, exec(t, db, `INSERT INTO identity (uid, name, description, idempotency_key, revision, created_at)
		VALUES ($1, 'three', 'test', 'other', 1, now())`, secondUID), "23514")
}

func TestClaimsNeedAnIdentityAndAKnownOwnerKind(t *testing.T) {
	db := openMigrated(t).db
	claim := `INSERT INTO identity_claim (identity_uid, owner_kind, claim_key, registered_at) VALUES ($1, $2, 'k', now())`
	constraintViolation(t, exec(t, db, claim, firstUID, "sandbox"), "23503")
	if err := insertIdentity(t, db, firstUID, "agent", nil); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, exec(t, db, claim, firstUID, "other"), "23514")
	postgres.Exec(t, db, claim, firstUID, "sandbox")
	constraintViolation(t, exec(t, db, claim, firstUID, "sandbox"), "23505")
}

func TestBindingWritesProjectExpiry(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	binding := &recordspb.PolicyBinding{Generation: 1, Spec: &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Namespace: "tools", Name: "account"},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: secondUID}},
		ExpiresAt:     timestamppb.New(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)),
	}}
	record := PolicyRecord{Kind: Binding, Name: "test-binding", UID: uuid.New(), Proto: &recordspb.PolicySet{}}
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Insert(&record) }); err == nil {
		t.Fatal("stored a PolicyBinding with a PolicySet record proto")
	}
	record.Proto = binding
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Insert(&record) }); err != nil {
		t.Fatal(err)
	}
	check := func(wantExpiry bool) {
		t.Helper()
		got, err := store.Policy(ctx, record.Kind, record.Name)
		if err != nil || !proto.Equal(got.Proto, record.Proto) {
			t.Fatalf("read binding = %v, %v; want %v", got.Proto, err, record.Proto)
		}
		var matches bool
		if err := store.db.QueryRowContext(ctx, `SELECT binding_expires_at IS NOT DISTINCT FROM
			CASE WHEN $2::boolean THEN '2026-12-12T00:00:00Z'::timestamptz END FROM policy_object WHERE uid=$1`,
			record.UID, wantExpiry).Scan(&matches); err != nil || !matches {
			t.Fatalf("projected expiry matches = %t, %v; want present=%t", matches, err, wantExpiry)
		}
	}
	check(true)
	binding.Spec.ExpiresAt = nil
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Update(&record) }); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestRequireMigratedPolicySets(t *testing.T) {
	store := openMigrated(t)
	postgres.Exec(t, store.db, `INSERT INTO policy_object (kind, name, uid, revision, record)
		VALUES ('PolicySet', 'example', $1, 11, $2)`, firstUID, []byte{1})
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := requireEmptyPolicySets(t.Context(), tx); err != errUnmigratedSets {
		t.Fatalf("migration guard = %v", err)
	}
}

func TestGitSelectorMigration(t *testing.T) {
	push := &resourcepb.GitPushRule{Refs: "refs/heads/test/*"}
	push.ProtoReflect().SetUnknown([]byte("\x12\x06create\x12\x09forcePush\x12\x06delete"))
	repo := &resourcepb.GitHubAPIRule{PullRequests: &resourcepb.GitHubPullRequestRule{}, Stacks: &resourcepb.GitHubStackRule{}}
	repo.PullRequests.ProtoReflect().SetUnknown([]byte("\x1a\x15\x0a\x13credentialPrincipal"))
	repo.Stacks.ProtoReflect().SetUnknown([]byte("\x2a\x28\x0a\x13credentialPrincipal\x12\x11refs/heads/test/*"))
	set := &recordspb.PolicySet{Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_Git{Git: &resourcepb.GitAccess{Repository: &resourcepb.GitSmartHTTPRule{Push: []*resourcepb.GitPushRule{push}}}}},
		{Permission: &resourcepb.Grant_Github{Github: &resourcepb.GitHubAccess{Repository: repo}}},
	}}}
	set.Generation = 7
	pin := &resourcepb.CredentialRef{Uid: secondUID}
	pin.ProtoReflect().SetUnknown([]byte("\x0a\x06github"))
	set.Spec.Grants[1].GetGithub().CredentialRef = pin
	store := openMigrated(t)
	ctx := t.Context()
	insert := func(uid string, record *recordspb.PolicySet) {
		t.Helper()
		wire, err := proto.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		postgres.Exec(t, store.db, `INSERT INTO policy_object (kind, name, uid, revision, record)
			VALUES ('PolicySet', $1, $2, 11, $3)`, uid, uid, wire)
	}
	read := func() *recordspb.PolicySet {
		t.Helper()
		var wire []byte
		if err := store.db.QueryRowContext(ctx, `SELECT record FROM policy_object WHERE uid = $1 AND revision = 11`, firstUID).Scan(&wire); err != nil {
			t.Fatal(err)
		}
		got := &recordspb.PolicySet{}
		if err := proto.Unmarshal(wire, got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	migrate := func() error {
		tx, err := store.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := migrateGitSelectors(ctx, tx); err != nil {
			return err
		}
		if err := migrateCredentialUIDs(ctx, tx); err != nil {
			return err
		}
		return tx.Commit()
	}
	insert(firstUID, set)
	invalid := proto.CloneOf(set)
	invalid.Spec.Grants[0].GetGit().Repository.Push[0].ProtoReflect().SetUnknown([]byte("\x12\x03new"))
	insert(secondUID, invalid)
	if err := migrate(); err == nil {
		t.Fatal("accepted unknown operation")
	}
	if !proto.Equal(read(), set) {
		t.Fatal("failed migration changed another policy")
	}
	postgres.Exec(t, store.db, `DELETE FROM policy_object WHERE uid = $1`, secondUID)
	pin.ProtoReflect().SetUnknown(nil)
	push.ProtoReflect().SetUnknown(nil)
	push.Operations = []resourcepb.GitPushRule_Operation{resourcepb.GitPushRule_OPERATION_CREATE, resourcepb.GitPushRule_OPERATION_FORCE_PUSH, resourcepb.GitPushRule_OPERATION_DELETE}
	repo.PullRequests = &resourcepb.GitHubPullRequestRule{EditOwn: true}
	repo.Stacks = &resourcepb.GitHubStackRule{MemberHeadRefs: []string{"refs/heads/test/*"}}
	for range 2 {
		if err := migrate(); err != nil {
			t.Fatal(err)
		}
		if got := read(); !proto.Equal(got, set) {
			t.Fatalf("migrated policy = %v, want %v", got, set)
		}
	}
}

func TestActionListBackfill(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	set := &recordspb.PolicySet{Generation: 7, Spec: &resourcepb.PolicySetSpec{}}
	if err := protojson.Unmarshal([]byte(`{"grants":[{"autoApprove":{
		"executionProfileId":"home", "actions":{"ha":["inspect","change"],"tools":["read"]},
		"homeAssistantEntityControl":{"entities":{"light.office":["turn_on","turn_off"]}}
	}}]}`), set.Spec); err != nil {
		t.Fatal(err)
	}
	set.ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 7})
	insert := func(uid string, spec *recordspb.PolicySet) {
		t.Helper()
		wire, err := proto.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		postgres.Exec(t, store.db, `INSERT INTO policy_object(kind,name,uid,revision,record) VALUES ('PolicySet',$1,$2,11,$3)`, uid, uid, wire)
	}
	insert(firstUID, set)
	bad := proto.CloneOf(set)
	bad.Spec.Grants[0].GetAutoApprove().GetHomeAssistantEntityControl().EntitiesV2 = map[string]*resourcepb.EntityServices{
		"light.office": {Services: []string{"turn_off", "turn_on"}},
	}
	insert(secondUID, bad)
	apply := func() error {
		return postgresdb.Transaction(ctx, store.db, sql.TxOptions{}, func(tx *sql.Tx) error { return backfillActionLists(ctx, tx) })
	}
	check := func() {
		t.Helper()
		record, err := store.Policy(ctx, Set, firstUID)
		if err != nil || record.Revision != 11 || !proto.Equal(record.Proto, set) {
			t.Fatalf("stored policy = %+v, %v", record, err)
		}
	}
	if err := apply(); err == nil {
		t.Fatal("accepted reordered services")
	}
	check()
	postgres.Exec(t, store.db, "DELETE FROM policy_object WHERE uid = $1", secondUID)
	policy := set.Spec.Grants[0].GetAutoApprove()
	policy.ActionsV2 = map[string]*resourcepb.ActionNames{
		"ha": {Names: []string{"inspect", "change"}}, "tools": {Names: []string{"read"}},
	}
	policy.GetHomeAssistantEntityControl().EntitiesV2 = map[string]*resourcepb.EntityServices{
		"light.office": {Services: []string{"turn_on", "turn_off"}},
	}
	for range 2 {
		if err := apply(); err != nil {
			t.Fatal(err)
		}
		check()
	}
}
