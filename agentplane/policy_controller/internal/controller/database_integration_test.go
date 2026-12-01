package policycontroller

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

var controllerDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &controllerDatabase))
}

func TestDatabaseBindingKeepsNativeGrantIdentityAndExpires(t *testing.T) {
	ctx := t.Context()
	store, err := identitystore.Open(ctx, controllerDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const namespace = "policy-test"
	bindingUID, setUID := uuid.New(), uuid.New()
	binding := &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding", Namespace: namespace, UID: types.UID(bindingUID.String()), Generation: 3},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Namespace: namespace, Name: "bound"}, PolicySets: []string{"set"},
		},
		Status: policyapi.Status{Conditions: []metav1.Condition{{
			Type: "EgressReady", Status: metav1.ConditionTrue, Reason: "Applied", LastTransitionTime: metav1.Now(),
		}}},
	}
	set := &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: "set", Namespace: namespace, UID: types.UID(setUID.String()), Generation: 2},
		Spec:       policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: "kubernetes_cluster_role_binding", ClusterRole: "read"}}},
	}
	record := func(kind identitystore.PolicyKind, name string, uid uuid.UUID, object any) *identitystore.PolicyRecord {
		t.Helper()
		data, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		return &identitystore.PolicyRecord{Kind: kind, Name: name, UID: uid, Object: data}
	}
	if err := store.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		if err := tx.Insert(record(identitystore.Set, set.Name, setUID, set)); err != nil {
			return err
		}
		return tx.Insert(record(identitystore.Binding, binding.Name, bindingUID, binding))
	}); err != nil {
		t.Fatal(err)
	}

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
	if !meta.IsStatusConditionTrue(binding.Status.Conditions, KubernetesReady) || !meta.IsStatusConditionTrue(binding.Status.Conditions, "EgressReady") {
		t.Fatalf("binding conditions = %+v", binding.Status.Conditions)
	}
	expires := metav1.NewTime(time.Now().Add(-time.Minute))
	binding.Spec.ExpiresAt = &expires
	binding.Generation++
	if err := store.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		return tx.Update(record(identitystore.Binding, binding.Name, bindingUID, binding))
	}); err != nil {
		t.Fatal(err)
	}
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
