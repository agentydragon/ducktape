// Package recordstest drives one kind's records.Operations through the real Crossplane reconciler against an
// in-memory service.
package recordstest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	Name           = "test-managed-record"
	namespace      = "test-record-namespace"
	declarationUID = "test-declaration-uid"
	RecordUID      = "test-record-uid"
)

// Store holds at most one record, the way the service keeps one per name; fake services answer from it.
type Store[S proto.Message] struct {
	current     records.Record[S]
	createdWith string
	creates     []string
	updates     []records.Key
	deletes     []records.Key
}

func (f *Store[S]) seed(spec S, createKey string) {
	f.current = records.Record[S]{Key: records.Key{Name: Name, UID: RecordUID}, Spec: spec}
	f.createdWith = createKey
}

func (f *Store[S]) Get(name, createKey string) (records.Record[S], error) {
	if f.current.Name != name || (createKey != "" && createKey != f.createdWith) {
		return records.Record[S]{}, status.Error(codes.NotFound, "record does not exist")
	}
	return f.current, nil
}

func (f *Store[S]) Create(name, key string, spec S) error {
	f.creates = append(f.creates, key)
	if f.current.UID != "" {
		if key != "" && key == f.createdWith && f.current.Name == name && proto.Equal(f.current.Spec, spec) {
			return nil
		}
		return status.Error(codes.AlreadyExists, "name in use")
	}
	f.seed(spec, key)
	return nil
}

func (f *Store[S]) Update(key records.Key, spec S) error {
	f.updates = append(f.updates, key)
	if f.current.Key != key {
		return status.Error(codes.FailedPrecondition, "record UID changed")
	}
	f.current.Spec = spec
	return nil
}

func (f *Store[S]) Delete(key records.Key) error {
	f.deletes = append(f.deletes, key)
	if f.current.Key != key {
		return status.Error(codes.FailedPrecondition, "record UID changed")
	}
	f.current = records.Record[S]{}
	return nil
}

type testManager struct {
	manager.Manager
	kube   client.Client
	scheme *runtime.Scheme
}

func (m *testManager) GetClient() client.Client   { return m.kube }
func (m *testManager) GetScheme() *runtime.Scheme { return m.scheme }

type fixture[M records.Declaration, S proto.Message] struct {
	store      *Store[S]
	controller *managed.Reconciler
	kube       client.Client
	cr         M
}

func (f fixture[M, S]) reconcile(t *testing.T, times int) {
	t.Helper()
	for range times {
		if _, err := f.controller.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.cr)}); err != nil {
			t.Fatal(err)
		}
	}
}

func (f fixture[M, S]) stored(t *testing.T) M {
	t.Helper()
	result := f.cr.DeepCopyObject().(M)
	if err := f.kube.Get(context.Background(), client.ObjectKeyFromObject(f.cr), result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (f fixture[M, S]) delete(t *testing.T) {
	t.Helper()
	if err := f.kube.Delete(context.Background(), f.stored(t)); err != nil {
		t.Fatal(err)
	}
	f.reconcile(t, 2)
	if err := f.kube.Get(context.Background(), client.ObjectKeyFromObject(f.cr), f.cr); !apierrors.IsNotFound(err) {
		t.Fatalf("declaration remains after delete: %v", err)
	}
}

// CheckCreateError verifies a service rejection reaches the declaration's Synced condition.
func CheckCreateError[M records.Declaration, S proto.Message](t *testing.T, cr M, ops records.Operations[M, S], message string) {
	t.Helper()
	cr.SetName(Name)
	cr.SetNamespace(namespace)
	cr.SetUID(declarationUID)
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionAll})
	scheme := runtime.NewScheme()
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr).WithStatusSubresource(cr).Build()
	f := fixture[M, S]{controller: records.NewReconciler(&testManager{kube: kube, scheme: scheme}, ops), kube: kube, cr: cr}
	f.reconcile(t, 2)
	condition := f.stored(t).GetCondition(xpv2.TypeSynced)
	if condition.Status != corev1.ConditionFalse || !strings.Contains(condition.Message, message) {
		t.Fatalf("Synced condition = %+v, want service error %q", condition, message)
	}
}

// CheckLifecycle creates, updates and deletes a declaration's record, recovers a create whose UID status lost, and
// leaves a same-name record another create made alone. The declaration starts with the initial spec; revise changes
// it to the revised one.
func CheckLifecycle[M records.Declaration, S proto.Message](t *testing.T, declarationFor func() M, opsFor func(*Store[S]) records.Operations[M, S],
	initial S, revised S, revise func(M),
) {
	t.Helper()
	setup := func(t *testing.T, prepare func(M, *Store[S])) fixture[M, S] {
		t.Helper()
		store := &Store[S]{}
		cr := declarationFor()
		cr.SetName(Name)
		cr.SetNamespace(namespace)
		cr.SetUID(declarationUID)
		cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionAll})
		if prepare != nil {
			prepare(cr, store)
		}
		scheme := runtime.NewScheme()
		if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
			t.Fatal(err)
		}
		kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr).WithStatusSubresource(cr).Build()
		return fixture[M, S]{store: store, controller: records.NewReconciler(&testManager{kube: kube, scheme: scheme}, opsFor(store)), kube: kube, cr: cr}
	}

	t.Run("create update delete", func(t *testing.T) {
		f := setup(t, nil)
		f.reconcile(t, 3)
		stored := f.stored(t)
		if observed := stored.RecordObservation().UID; observed != RecordUID || stored.GetCondition(xpv2.TypeReady).Status != corev1.ConditionTrue {
			t.Fatalf("observed UID %q, conditions %v", observed, stored.GetCondition(xpv2.TypeReady))
		}
		if keys := f.store.creates; len(keys) != 1 || keys[0] != "crossplane-provider-agentplane/"+declarationUID || !proto.Equal(f.store.current.Spec, initial) {
			t.Fatalf("create keys %+v, current spec %v", keys, f.store.current.Spec)
		}
		revise(stored)
		if err := f.kube.Update(context.Background(), stored); err != nil {
			t.Fatal(err)
		}
		f.reconcile(t, 2)
		wantKey := records.Key{Name: Name, UID: RecordUID}
		if updates := f.store.updates; len(updates) != 1 || updates[0] != wantKey || !proto.Equal(f.store.current.Spec, revised) {
			t.Fatalf("after update calls %+v, current spec %v", updates, f.store.current.Spec)
		}
		// The record name comes from immutable Kubernetes metadata, even if an annotation has been edited.
		stored = f.stored(t)
		meta.SetExternalName(stored, "another-test-name")
		if err := f.kube.Update(context.Background(), stored); err != nil {
			t.Fatal(err)
		}
		f.delete(t)
		if deletes := f.store.deletes; len(deletes) != 1 || deletes[0] != wantKey || f.store.current.UID != "" {
			t.Fatalf("delete calls %+v, current record %v", deletes, f.store.current.Key)
		}
	})

	t.Run("observe committed create with missing status", func(t *testing.T) {
		f := setup(t, func(cr M, store *Store[S]) {
			meta.SetExternalCreatePending(cr, time.Now())
			meta.SetExternalName(cr, Name)
			store.seed(initial, "crossplane-provider-agentplane/"+declarationUID)
		})
		f.reconcile(t, 3)
		if uid := f.stored(t).RecordObservation().UID; uid != RecordUID || len(f.store.creates)+len(f.store.updates) != 0 {
			t.Fatalf("observed UID %q after %d writes", uid, len(f.store.creates)+len(f.store.updates))
		}
	})

	t.Run("same name with another create key", func(t *testing.T) {
		f := setup(t, func(cr M, store *Store[S]) {
			// A previous successful create does not identify a same-name replacement.
			meta.SetExternalCreateSucceeded(cr, time.Now())
			store.seed(initial, "another-key")
		})
		f.reconcile(t, 1)
		stored := f.stored(t)
		if cond := stored.GetCondition(xpv2.TypeSynced); cond.Status != corev1.ConditionFalse || stored.RecordObservation().UID != "" {
			t.Fatalf("Synced condition %+v, observed record %q", cond, stored.RecordObservation().UID)
		}
		f.delete(t)
		if len(f.store.creates) != 0 || len(f.store.updates) != 0 || len(f.store.deletes) != 0 || f.store.current.UID != RecordUID {
			t.Fatalf("foreign record changed: %+v", f.store)
		}
	})
}
