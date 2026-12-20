package policycontroller

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var controllerDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &controllerDatabase))
}

func TestStaleBindingCannotExpireOrPublishStatus(t *testing.T) {
	ctx := t.Context()
	store, err := identitystore.Open(ctx, controllerDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := &Reconciler{Policies: store}
	now := time.Now()
	expires := metav1.NewTime(now.Add(-time.Minute))
	binding := &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: "renewed"}, Spec: policyapi.PolicyBindingSpec{ExpiresAt: &expires, Subject: policyapi.Subject{Namespace: "tools", Name: "bound"}, PolicySetRefs: []policyapi.SetReference{{UID: uuid.NewString()}}}}
	insertPolicy(t, store, binding)
	oldGeneration := *binding
	binding.Spec.ExpiresAt = nil
	updateStoredPolicy(t, store, binding)
	oldUID := oldGeneration
	oldUID.Generation = binding.Generation
	oldUID.UID = types.UID(uuid.NewString())
	for change, stale := range map[string]*policyapi.PolicyBinding{"generation": &oldGeneration, "uid": &oldUID} {
		if _, _, err := expireBinding(ctx, store, stale, now); !errors.Is(err, identitystore.ErrPolicyChanged) {
			t.Fatalf("expiry with stale %s: %v", change, err)
		}
		if err := r.databaseBindingStatus(ctx, stale, expansion{reason: "Applied"}); !errors.Is(err, identitystore.ErrPolicyChanged) {
			t.Fatalf("status with stale %s: %v", change, err)
		}
	}
}

func TestDatabaseBindingKeepsNativeGrantIdentityAndExpires(t *testing.T) {
	ctx := t.Context()
	store, err := identitystore.Open(ctx, controllerDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const namespace = "policy-test"
	binding := &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding", Namespace: namespace, Generation: 3},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Namespace: namespace, Name: "bound"},
		},
		Status: policyapi.Status{Conditions: []metav1.Condition{{
			Type: "EnvironmentReady", Status: metav1.ConditionTrue, Reason: "Applied", LastTransitionTime: metav1.Now(),
		}}},
	}
	set := &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: "set", Namespace: namespace, Generation: 2},
		Spec:       policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: "kubernetes_cluster_role_binding", ClusterRole: "read"}}},
	}
	insertPolicy(t, store, set)
	binding.Spec.PolicySetRefs = []policyapi.SetReference{{UID: string(set.UID)}}
	insertPolicy(t, store, binding)

	account := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "bound", UID: "sa-uid"}}
	role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "read"}}
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	index := func(object client.Object) []string { return []string{object.GetAnnotations()[BindingAnnotation]} }
	r := &Reconciler{
		PolicyNamespace: namespace, SubjectNamespaces: []string{namespace}, Policies: store,
	}
	// A prior reconcile already built the native grant at its deterministic name.
	priorNative := r.render(bindingOwner, binding, account, native{Role: policyapi.RoleRef{Kind: "ClusterRole", Name: role.Name}})
	priorNative.SetUID("native-existing")
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(account, role, priorNative).
		WithIndex(&rbacv1.RoleBinding{}, nativeBindingIndex, index).
		WithIndex(&rbacv1.ClusterRoleBinding{}, nativeBindingIndex, index).Build()
	r.Client, r.APIReader = kube, kube
	req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(binding)}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	var native rbacv1.ClusterRoleBinding
	if err := kube.Get(ctx, client.ObjectKeyFromObject(priorNative), &native); err != nil || native.UID != priorNative.GetUID() {
		t.Fatalf("existing native grant was replaced: uid=%s err=%v", native.UID, err)
	}
	if err := r.readBinding(ctx, req.NamespacedName, binding); err != nil {
		t.Fatal(err)
	}
	if !meta.IsStatusConditionTrue(binding.Status.Conditions, KubernetesReady) || !meta.IsStatusConditionTrue(binding.Status.Conditions, "EnvironmentReady") {
		t.Fatalf("binding conditions = %+v", binding.Status.Conditions)
	}
	expires := metav1.NewTime(time.Now().Add(-time.Minute))
	binding.Spec.ExpiresAt = &expires
	updateStoredPolicy(t, store, binding)
	if seconds, err := store.PolicyBindingExpiryOverdue(ctx); err != nil || seconds < 59 {
		t.Fatalf("expiry overdue before cleanup = %g, %v", seconds, err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Policy(ctx, identitystore.Binding, binding.Name); !errors.Is(err, identitystore.ErrPolicyNotFound) {
		t.Fatalf("expired binding survived: %v", err)
	}
	if seconds, err := store.PolicyBindingExpiryOverdue(ctx); err != nil || seconds != 0 {
		t.Fatalf("expiry overdue after cleanup = %g, %v", seconds, err)
	}
	if err := kube.Get(ctx, client.ObjectKeyFromObject(priorNative), &native); !policyNotFound(err) {
		t.Fatalf("expired native grant survived: %v", err)
	}
}

// testEnvironments answers GetEnvironment with the error stored for the Sandbox UID, or a descriptor without one.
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
	r := &Reconciler{PolicyNamespace: namespace, Policies: store, Environments: testEnvironments{
		gone:       status.Error(codes.NotFound, "environment not found"),
		unanswered: status.Error(codes.Unavailable, "Environments is restarting"),
	}}
	queue := databasePolicyQueue{reconciler: r, events: make(chan event.GenericEvent, 8)}
	if _, err := queue.refresh(t.Context(), nil); err == nil {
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
	record := identitystore.PolicyRecord{Kind: storedPolicyKind(object), Name: object.GetName(), UID: uid, Object: doc}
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
		return updatePolicyObject(tx, &record, object)
	}); err != nil {
		t.Fatal(err)
	}
}

func readStoredPolicy(t *testing.T, store *identitystore.Store, name string, object client.Object) {
	t.Helper()
	record, err := store.Policy(t.Context(), storedPolicyKind(object), name)
	if err != nil {
		t.Fatal(err)
	}
	if err := record.Decode(object); err != nil {
		t.Fatal(err)
	}
}

func deleteStoredPolicy(t *testing.T, store *identitystore.Store, kind identitystore.PolicyKind, name string) {
	t.Helper()
	if err := store.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(kind, name)
		if errors.Is(err, identitystore.ErrPolicyNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return tx.Delete(record)
	}); err != nil {
		t.Fatal(err)
	}
}
