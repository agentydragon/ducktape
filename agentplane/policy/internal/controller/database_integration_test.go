package policycontroller

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var controllerDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &controllerDatabase))
}

func TestStaleBindingCannotExpire(t *testing.T) {
	ctx := t.Context()
	store, err := identitystore.Open(ctx, controllerDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now()
	binding := &recordspb.PolicyBinding{Generation: 1, Spec: &resourcepb.PolicyBindingSpec{
		ExpiresAt: timestamppb.New(now.Add(-time.Minute)), Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: insertSet(t, store)}},
	}}
	insertPolicy(t, store, identitystore.Binding, "renewed", binding)
	oldGeneration, err := store.Policy(ctx, identitystore.Binding, "renewed")
	if err != nil {
		t.Fatal(err)
	}
	renewed := proto.CloneOf(binding)
	renewed.Spec.ExpiresAt = nil
	renewed.Generation++
	updateStoredPolicy(t, store, identitystore.Binding, "renewed", renewed)
	oldUID := oldGeneration
	stored := proto.CloneOf(oldGeneration.Proto.(*recordspb.PolicyBinding))
	stored.Generation = renewed.Generation
	oldUID.Proto, oldUID.UID = stored, uuid.New()
	for change, stale := range map[string]identitystore.PolicyRecord{"generation": oldGeneration, "uid": oldUID} {
		if _, _, err := expireBinding(ctx, store, stale, now); !errors.Is(err, identitystore.ErrPolicyChanged) {
			t.Fatalf("expiry with stale %s: %v", change, err)
		}
	}
}

func TestCatalogExpiryWithdrawsDueBindingsAndWakesForTheNext(t *testing.T) {
	ctx := t.Context()
	store, err := identitystore.Open(ctx, controllerDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	// PolicyService keeps times at PostgreSQL's microsecond precision.
	now := time.Now().Truncate(time.Microsecond)
	set := insertSet(t, store)
	binding := func(expires *timestamppb.Timestamp) *recordspb.PolicyBinding {
		return &recordspb.PolicyBinding{Generation: 1, Spec: &resourcepb.PolicyBindingSpec{
			ExpiresAt: expires, Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: set}},
		}}
	}
	insertPolicy(t, store, identitystore.Binding, "due", binding(timestamppb.New(now.Add(-time.Second))))
	insertPolicy(t, store, identitystore.Binding, "later", binding(timestamppb.New(now.Add(4*time.Second))))
	insertPolicy(t, store, identitystore.Binding, "standing", binding(nil))
	remaining := func() []string {
		t.Helper()
		records, err := store.Policies(ctx, identitystore.Binding)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, record := range records {
			names = append(names, record.Name)
		}
		slices.Sort(names)
		return names
	}

	sweep := time.Hour
	if next, err := expireCatalogBindings(ctx, store, sweep, now); err != nil || next != 4*time.Second {
		t.Fatalf("first pass = %v, %v; want to wake when the next binding expires", next, err)
	}
	if got := remaining(); !slices.Equal(got, []string{"later", "standing"}) {
		t.Fatalf("bindings after the first pass = %v", got)
	}
	if next, err := expireCatalogBindings(ctx, store, sweep, now.Add(4*time.Second)); err != nil || next != sweep {
		t.Fatalf("second pass = %v, %v; want the sweep interval", next, err)
	}
	if got := remaining(); !slices.Equal(got, []string{"standing"}) {
		t.Fatalf("bindings after the second pass = %v", got)
	}
}

// insertPolicy seeds the controller's input records, including conditions that production
// controllers may have already written.
func insertPolicy(t *testing.T, store *identitystore.Store, kind identitystore.PolicyKind, name string, stored proto.Message) uuid.UUID {
	t.Helper()
	record := identitystore.PolicyRecord{Kind: kind, Name: name, UID: uuid.New(), Proto: stored}
	if err := store.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error { return tx.Insert(&record) }); err != nil {
		t.Fatal(err)
	}
	return record.UID
}

// insertSet stores a PolicySet for test bindings to name, and returns its UID.
func insertSet(t *testing.T, store *identitystore.Store) string {
	t.Helper()
	return insertPolicy(t, store, identitystore.Set, "test-set", &recordspb.PolicySet{Generation: 1, Spec: &resourcepb.PolicySetSpec{
		Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"test.example.org"}}}}},
	}}).String()
}

func updateStoredPolicy(t *testing.T, store *identitystore.Store, kind identitystore.PolicyKind, name string, stored proto.Message) {
	t.Helper()
	if err := store.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(kind, name)
		if err != nil {
			return err
		}
		record.Proto = stored
		return tx.Update(&record)
	}); err != nil {
		t.Fatal(err)
	}
}
