package policycontroller

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/reference"
	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
	expires := metav1.NewTime(now.Add(-time.Minute))
	binding := &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: "renewed"}, Spec: policyapi.PolicyBindingSpec{ExpiresAt: &expires, Subject: policyapi.Subject{Namespace: "tools", Name: "bound"}, PolicySetRefs: []policyapi.SetReference{{UID: uuid.NewString()}}}}
	insertPolicy(t, store, binding)
	oldGeneration, err := store.Policy(ctx, identitystore.Binding, binding.Name)
	if err != nil {
		t.Fatal(err)
	}
	binding.Spec.ExpiresAt = nil
	updateStoredPolicy(t, store, binding)
	oldUID := oldGeneration
	stored := proto.CloneOf(oldGeneration.Proto.(*recordspb.PolicyBinding))
	stored.Generation = binding.Generation
	oldUID.Proto, oldUID.UID = stored, uuid.New()
	for change, stale := range map[string]identitystore.PolicyRecord{"generation": oldGeneration, "uid": oldUID} {
		if _, _, err := expireBinding(ctx, store, stale, now); !errors.Is(err, identitystore.ErrPolicyChanged) {
			t.Fatalf("expiry with stale %s: %v", change, err)
		}
	}
}

type testEnvironments map[types.UID]error

func (e testEnvironments) GetEnvironment(
	_ context.Context, request *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption,
) (*environmentpb.EnvironmentDescriptor, error) {
	if err := e[types.UID(request.GetEnvironmentUid())]; err != nil {
		return nil, err
	}
	return &environmentpb.EnvironmentDescriptor{}, nil
}

func TestPolicyRecordsGoWithTheirSandbox(t *testing.T) {
	store := openControllerStore(t)
	const namespace = "policy-test"
	owned := func(name string, sandbox types.UID) *policyapi.PolicyBinding {
		binding := &policyapi.PolicyBinding{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, OwnerReferences: []metav1.OwnerReference{{
				APIVersion: reference.SandboxAPIVersion, Kind: reference.SandboxKind, Name: "test-sandbox-" + name, UID: sandbox,
			}}},
			Spec: policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Namespace: namespace, Name: "bound"}, PolicySetRefs: []policyapi.SetReference{{UID: uuid.NewString()}}},
		}
		insertPolicy(t, store, binding)
		return binding
	}
	live, gone, unanswered := types.UID(uuid.NewString()), types.UID(uuid.NewString()), types.UID(uuid.NewString())
	owned("test-live", live)
	owned("test-gone", gone)
	owned("test-unanswered", unanswered)
	r := &OwnerCleanup{Policies: store, Environments: testEnvironments{
		gone:       status.Error(codes.NotFound, "environment not found"),
		unanswered: status.Error(codes.Unavailable, "Environments is restarting"),
	}}
	if err := r.refresh(t.Context()); err == nil {
		t.Fatal("a Sandbox owner EnvironmentService did not answer for went unreported")
	}
	for name, kept := range map[string]bool{"test-live": true, "test-gone": false, "test-unanswered": true} {
		_, err := store.Policy(t.Context(), identitystore.Binding, name)
		if errors.Is(err, identitystore.ErrPolicyNotFound) == kept {
			t.Errorf("binding %s: read %v, want it kept: %v", name, err, kept)
		}
	}
}

// openControllerStore gives each test an isolated catalog and its production change feed.
func openControllerStore(t *testing.T) *identitystore.Store {
	t.Helper()
	store, err := identitystore.Open(t.Context(), controllerDatabase.Clone(t), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}

func storedPolicyKind(object client.Object) identitystore.PolicyKind {
	switch object.(type) {
	case *policyapi.PolicySet:
		return identitystore.Set
	case *policyapi.PolicyBinding:
		return identitystore.Binding
	default:
		panic("not a policy record")
	}
}

// insertPolicy seeds the controller's input records, including owner references
// and conditions that production controllers may have already written.
func insertPolicy(t *testing.T, store *identitystore.Store, object client.Object) {
	t.Helper()
	uid := uuid.New()
	object.SetUID(types.UID(uid.String()))
	if object.GetGeneration() == 0 {
		object.SetGeneration(1)
	}
	doc, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := rpc.StoredPolicy(object)
	if err != nil {
		t.Fatal(err)
	}
	record := identitystore.PolicyRecord{Kind: storedPolicyKind(object), Name: object.GetName(), UID: uid, Object: doc, Proto: stored}
	if err := store.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error { return tx.Insert(&record) }); err != nil {
		t.Fatal(err)
	}
	object.SetResourceVersion(strconv.FormatInt(record.Revision, 10))
}

func updateStoredPolicy(t *testing.T, store *identitystore.Store, object client.Object) {
	t.Helper()
	var identityUID uuid.NullUUID
	if binding, ok := object.(*policyapi.PolicyBinding); ok && binding.Spec.Subject.Identity != nil {
		ref := binding.Spec.Subject.Identity
		identity, err := store.Create(t.Context(), ref.Name, "test", nil)
		if err != nil {
			t.Fatal(err)
		}
		ref.UID, ref.Name = identity.UID.String(), ""
		identityUID = uuid.NullUUID{UUID: identity.UID, Valid: true}
	}
	if err := store.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(storedPolicyKind(object), object.GetName())
		if err != nil {
			return err
		}
		record.IdentityUID = identityUID
		object.SetGeneration(object.GetGeneration() + 1)
		record.Object, err = json.Marshal(object)
		if err != nil {
			return err
		}
		if record.Proto, err = rpc.StoredPolicy(object); err != nil {
			return err
		}
		return tx.Update(&record)
	}); err != nil {
		t.Fatal(err)
	}
}
