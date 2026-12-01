package policy

import (
	"context"
	"testing"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc"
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
	name           = "test-managed-policy"
	namespace      = "test-policy-namespace"
	declarationUID = "test-declaration-uid"
	recordUID      = "test-record-uid"
)

type testStore[S proto.Message] struct {
	current     record[S]
	createdWith string
	creates     []string
	updates     []recordKey
	deletes     []recordKey
}

func (f *testStore[S]) seed(spec S, createKey string) {
	f.current = record[S]{identity: &policypb.PolicyResourceIdentity{Namespace: namespace, Name: name, Uid: recordUID}, spec: spec}
	f.createdWith = createKey
}

func (f *testStore[S]) get(name, createKey string) (record[S], error) {
	if f.current.identity.GetName() != name || (createKey != "" && createKey != f.createdWith) {
		return record[S]{}, status.Error(codes.NotFound, "record does not exist")
	}
	return f.current, nil
}

func (f *testStore[S]) create(name, key string, spec S) error {
	f.creates = append(f.creates, key)
	if f.current.identity != nil {
		if key != "" && key == f.createdWith && f.current.identity.GetName() == name && proto.Equal(f.current.spec, spec) {
			return nil
		}
		return status.Error(codes.AlreadyExists, "name in use")
	}
	f.seed(spec, key)
	return nil
}

func (f *testStore[S]) update(key recordKey, spec S) error {
	f.updates = append(f.updates, key)
	if f.current.identity.GetName() != key.name || f.current.identity.GetUid() != key.recordUID {
		return status.Error(codes.FailedPrecondition, "record UID changed")
	}
	f.current.spec = spec
	return nil
}

func (f *testStore[S]) delete(key recordKey) error {
	f.deletes = append(f.deletes, key)
	if f.current.identity.GetName() != key.name || f.current.identity.GetUid() != key.recordUID {
		return status.Error(codes.FailedPrecondition, "record UID changed")
	}
	f.current = record[S]{}
	return nil
}

type setService struct {
	PolicyService
	*testStore[*resourcepb.PolicySetSpec]
}

func (f setService) GetPolicySet(_ context.Context, in *policypb.GetPolicySetRequest, _ ...grpc.CallOption) (*policypb.GetPolicySetResponse, error) {
	got, err := f.get(in.GetName(), in.GetCreateIdempotencyKey())
	return &policypb.GetPolicySetResponse{PolicySet: &policypb.PolicySet{Identity: got.identity, Spec: got.spec}}, err
}

func (f setService) CreatePolicySet(_ context.Context, in *policypb.CreatePolicySetRequest, _ ...grpc.CallOption) (*policypb.CreatePolicySetResponse, error) {
	return &policypb.CreatePolicySetResponse{}, f.create(in.GetName(), in.GetIdempotencyKey(), in.GetSpec())
}

func (f setService) UpdatePolicySet(_ context.Context, in *policypb.UpdatePolicySetRequest, _ ...grpc.CallOption) (*policypb.UpdatePolicySetResponse, error) {
	return &policypb.UpdatePolicySetResponse{}, f.update(recordKey{in.GetName(), in.GetRecordUid()}, in.GetSpec())
}

func (f setService) DeletePolicySet(_ context.Context, in *policypb.DeletePolicySetRequest, _ ...grpc.CallOption) (*policypb.DeletePolicySetResponse, error) {
	return &policypb.DeletePolicySetResponse{}, f.delete(recordKey{in.GetName(), in.GetRecordUid()})
}

type bindingService struct {
	PolicyService
	*testStore[*resourcepb.PolicyBindingSpec]
}

func (f bindingService) GetPolicyBinding(_ context.Context, in *policypb.GetPolicyBindingRequest, _ ...grpc.CallOption) (*policypb.GetPolicyBindingResponse, error) {
	got, err := f.get(in.GetName(), in.GetCreateIdempotencyKey())
	return &policypb.GetPolicyBindingResponse{Binding: &policypb.PolicyBinding{Identity: got.identity, Spec: got.spec}}, err
}

func (f bindingService) CreatePolicyBinding(_ context.Context, in *policypb.CreatePolicyBindingRequest, _ ...grpc.CallOption) (*policypb.CreatePolicyBindingResponse, error) {
	return &policypb.CreatePolicyBindingResponse{}, f.create(in.GetName(), in.GetIdempotencyKey(), in.GetSpec())
}

func (f bindingService) UpdatePolicyBinding(_ context.Context, in *policypb.UpdatePolicyBindingRequest, _ ...grpc.CallOption) (*policypb.UpdatePolicyBindingResponse, error) {
	return &policypb.UpdatePolicyBindingResponse{}, f.update(recordKey{in.GetName(), in.GetRecordUid()}, in.GetSpec())
}

func (f bindingService) DeletePolicyBinding(_ context.Context, in *policypb.DeletePolicyBindingRequest, _ ...grpc.CallOption) (*policypb.DeletePolicyBindingResponse, error) {
	return &policypb.DeletePolicyBindingResponse{}, f.delete(recordKey{in.GetName(), in.GetRecordUid()})
}

type testManager struct {
	manager.Manager
	kube   client.Client
	scheme *runtime.Scheme
}

func (m *testManager) GetClient() client.Client   { return m.kube }
func (m *testManager) GetScheme() *runtime.Scheme { return m.scheme }

type testFixture[M declaration, S proto.Message] struct {
	store      *testStore[S]
	controller *managed.Reconciler
	kube       client.Client
	cr         M
}

func (f testFixture[M, S]) reconcile(t *testing.T, times int) {
	t.Helper()
	for range times {
		if _, err := f.controller.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.cr)}); err != nil {
			t.Fatal(err)
		}
	}
}

func (f testFixture[M, S]) stored(t *testing.T) M {
	t.Helper()
	result := f.cr.DeepCopyObject().(M)
	if err := f.kube.Get(context.Background(), client.ObjectKeyFromObject(f.cr), result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (f testFixture[M, S]) delete(t *testing.T) {
	t.Helper()
	if err := f.kube.Delete(context.Background(), f.stored(t)); err != nil {
		t.Fatal(err)
	}
	f.reconcile(t, 2)
	if err := f.kube.Get(context.Background(), client.ObjectKeyFromObject(f.cr), f.cr); !apierrors.IsNotFound(err) {
		t.Fatalf("declaration remains after delete: %v", err)
	}
}

func checkLifecycle[M declaration, S proto.Message](t *testing.T, declarationFor func() M, opsFor func(*testStore[S]) operations[M, S],
	initial S, revised S, revise func(M),
) {
	t.Helper()
	fixture := func(t *testing.T, prepare func(M, *testStore[S])) testFixture[M, S] {
		t.Helper()
		store := &testStore[S]{}
		cr := declarationFor()
		cr.SetName(name)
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
		return testFixture[M, S]{store: store, controller: newReconciler(&testManager{kube: kube, scheme: scheme}, opsFor(store)), kube: kube, cr: cr}
	}

	t.Run("create update delete", func(t *testing.T) {
		f := fixture(t, nil)
		f.reconcile(t, 3)
		stored := f.stored(t)
		if observed := stored.PolicyObservation().UID; observed != recordUID || stored.GetCondition(xpv2.TypeReady).Status != corev1.ConditionTrue {
			t.Fatalf("observed UID %q, conditions %v", observed, stored.GetCondition(xpv2.TypeReady))
		}
		if keys := f.store.creates; len(keys) != 1 || keys[0] != "crossplane-provider-agentplane/"+declarationUID || !proto.Equal(f.store.current.spec, initial) {
			t.Fatalf("create keys %+v, current spec %v", keys, f.store.current.spec)
		}
		revise(stored)
		if err := f.kube.Update(context.Background(), stored); err != nil {
			t.Fatal(err)
		}
		f.reconcile(t, 2)
		wantKey := recordKey{name, recordUID}
		if updates := f.store.updates; len(updates) != 1 || updates[0] != wantKey || !proto.Equal(f.store.current.spec, revised) {
			t.Fatalf("after update calls %+v, current spec %v", updates, f.store.current.spec)
		}
		// The record name comes from immutable Kubernetes metadata, even if an annotation has been edited.
		stored = f.stored(t)
		meta.SetExternalName(stored, "another-test-name")
		if err := f.kube.Update(context.Background(), stored); err != nil {
			t.Fatal(err)
		}
		f.delete(t)
		if deletes := f.store.deletes; len(deletes) != 1 || deletes[0] != wantKey || f.store.current.identity != nil {
			t.Fatalf("delete calls %+v, current identity %v", deletes, f.store.current.identity)
		}
	})

	t.Run("observe committed create with missing status", func(t *testing.T) {
		f := fixture(t, func(cr M, store *testStore[S]) {
			meta.SetExternalCreatePending(cr, time.Now())
			meta.SetExternalName(cr, name)
			store.seed(initial, "crossplane-provider-agentplane/"+declarationUID)
		})
		f.reconcile(t, 3)
		if uid := f.stored(t).PolicyObservation().UID; uid != recordUID || len(f.store.creates)+len(f.store.updates) != 0 {
			t.Fatalf("observed UID %q after %d writes", uid, len(f.store.creates)+len(f.store.updates))
		}
	})

	t.Run("same name with another create key", func(t *testing.T) {
		f := fixture(t, func(cr M, store *testStore[S]) {
			// A previous successful create does not identify a same-name replacement.
			meta.SetExternalCreateSucceeded(cr, time.Now())
			store.seed(initial, "another-key")
		})
		f.reconcile(t, 1)
		stored := f.stored(t)
		if cond := stored.GetCondition(xpv2.TypeSynced); cond.Status != corev1.ConditionFalse || stored.PolicyObservation().UID != "" {
			t.Fatalf("Synced condition %+v, observed record %q", cond, stored.PolicyObservation().UID)
		}
		f.delete(t)
		if len(f.store.creates) != 0 || len(f.store.updates) != 0 || len(f.store.deletes) != 0 || f.store.current.identity.GetUid() != recordUID {
			t.Fatalf("foreign record changed: %+v", f.store)
		}
	})
}

func TestPolicySetLifecycle(t *testing.T) {
	checkLifecycle(t, func() *v1alpha1.PolicySet {
		return &v1alpha1.PolicySet{Spec: v1alpha1.PolicySetSpec{
			ForProvider: policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: "egress", Hosts: []string{"one.test"}}}},
		}}
	}, func(store *testStore[*resourcepb.PolicySetSpec]) operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec] {
		return sets(setService{testStore: store})
	}, &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{Type: "egress", Hosts: []string{"one.test"}}}},
		&resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{Type: "egress", Hosts: []string{"two.test"}}}},
		func(cr *v1alpha1.PolicySet) { cr.Spec.ForProvider.Rules[0].Hosts = []string{"two.test"} })
}

func TestPolicyBindingLifecycle(t *testing.T) {
	checkLifecycle(t, func() *v1alpha1.PolicyBinding {
		return &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{
			ForProvider: policyapi.PolicyBindingSpec{
				Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "test-identity"}}, PolicySets: []string{"test-set-one"},
			},
		}}
	}, func(store *testStore[*resourcepb.PolicyBindingSpec]) operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec] {
		return bindings(bindingService{testStore: store})
	}, &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "test-identity"}}, PolicySets: []string{"test-set-one"}},
		&resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "test-identity"}}, PolicySets: []string{"test-set-two"}},
		func(cr *v1alpha1.PolicyBinding) { cr.Spec.ForProvider.PolicySets = []string{"test-set-two"} })
}
