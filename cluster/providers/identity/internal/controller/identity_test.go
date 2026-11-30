package controller

import (
	"context"
	"fmt"
	"testing"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/identity/apis/v1alpha1"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type fakeRecord struct {
	uid         string
	description string
	declaration string
	claims      int
}

// fakePolicyService answers the declared RPCs as PolicyService documents them.
type fakePolicyService struct {
	records map[string]*fakeRecord
	minted  int
}

func newFakePolicyService() *fakePolicyService {
	return &fakePolicyService{records: map[string]*fakeRecord{}}
}

func (f *fakePolicyService) DeclareIdentity(_ context.Context, in *policypb.DeclareIdentityRequest, _ ...grpc.CallOption) (*policypb.DeclareIdentityResponse, error) {
	record, exists := f.records[in.GetName()]
	if exists && record.declaration != in.GetDeclaration() {
		return nil, status.Error(codes.AlreadyExists, "name held by another declaration")
	}
	if !exists {
		f.minted++
		record = &fakeRecord{uid: fmt.Sprintf("record-uid-%d", f.minted), declaration: in.GetDeclaration()}
		f.records[in.GetName()] = record
	}
	record.description = in.GetDescription()
	return &policypb.DeclareIdentityResponse{Identity: &policypb.Identity{
		Identity: &policypb.PolicyResourceIdentity{Name: in.GetName(), Uid: record.uid},
		Spec:     &resourcepb.IdentitySpec{Description: record.description},
		Declared: true,
	}}, nil
}

func (f *fakePolicyService) WithdrawDeclaredIdentity(_ context.Context, in *policypb.WithdrawDeclaredIdentityRequest, _ ...grpc.CallOption) (*policypb.WithdrawDeclaredIdentityResponse, error) {
	record, exists := f.records[in.GetName()]
	if !exists {
		return &policypb.WithdrawDeclaredIdentityResponse{}, nil
	}
	if record.uid != in.GetUid() || record.declaration != in.GetDeclaration() {
		return nil, status.Error(codes.FailedPrecondition, "not the declared incarnation")
	}
	if record.claims > 0 {
		return nil, status.Error(codes.FailedPrecondition, "Identity has claims")
	}
	delete(f.records, in.GetName())
	return &policypb.WithdrawDeclaredIdentityResponse{}, nil
}

type testManager struct {
	manager.Manager
	kube   client.Client
	scheme *runtime.Scheme
}

func (m *testManager) GetClient() client.Client   { return m.kube }
func (m *testManager) GetScheme() *runtime.Scheme { return m.scheme }

func newIdentity(description string) *v1alpha1.Identity {
	return &v1alpha1.Identity{
		ObjectMeta: metav1.ObjectMeta{Name: "fake-agent", Namespace: "fake-namespace", UID: types.UID("object-uid-1")},
		Spec: v1alpha1.IdentitySpec{
			ManagedResourceSpec: xpv2.ManagedResourceSpec{ManagementPolicies: xpv2.ManagementPolicies{xpv2.ManagementActionAll}},
			ForProvider:         v1alpha1.IdentityParameters{Description: description},
		},
	}
}

func newReconcilerFor(t *testing.T, policy PolicyService, objects ...client.Object) (*managed.Reconciler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithStatusSubresource(&v1alpha1.Identity{}).Build()
	return newReconciler(&testManager{kube: kube, scheme: scheme}, policy), kube
}

func reconcileOnce(t *testing.T, r *managed.Reconciler, cr *v1alpha1.Identity) error {
	t.Helper()
	_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(cr)})
	return err
}

func get(t *testing.T, kube client.Client, cr *v1alpha1.Identity) *v1alpha1.Identity {
	t.Helper()
	stored := &v1alpha1.Identity{}
	if err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), stored); err != nil {
		t.Fatal(err)
	}
	return stored
}

func TestCreateDeclaresTheRecordAndReportsItsOwnUID(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("A fake agent")
	r, kube := newReconcilerFor(t, policy, cr)

	for range 2 {
		if err := reconcileOnce(t, r, cr); err != nil {
			t.Fatal(err)
		}
	}
	stored := get(t, kube, cr)
	if got := meta.GetExternalName(stored); got != "fake-agent" {
		t.Fatalf("external name = %q, want the object name", got)
	}
	record := policy.records["fake-agent"]
	if record == nil || record.declaration != "fake-namespace/fake-agent" || record.description != "A fake agent" {
		t.Fatalf("record = %+v", record)
	}
	if got := stored.Status.AtProvider.UID; got != record.uid || got == string(stored.UID) {
		t.Fatalf("status UID = %q, want the record UID %q, not metadata.uid", got, record.uid)
	}
}

func TestReappliedManifestKeepsTheRecordUID(t *testing.T) {
	policy := newFakePolicyService()
	first := newIdentity("A fake agent")
	r, kube := newReconcilerFor(t, policy, first)
	for range 2 {
		if err := reconcileOnce(t, r, first); err != nil {
			t.Fatal(err)
		}
	}
	original := policy.records["fake-agent"].uid

	// An unchanged re-apply reconciles again.
	if err := reconcileOnce(t, r, first); err != nil {
		t.Fatal(err)
	}
	if got := get(t, kube, first).Status.AtProvider.UID; got != original {
		t.Fatalf("UID after re-apply = %q, want %q", got, original)
	}

	// An object deleted with the Orphan policy and applied again is a new object (new metadata.uid)
	// declaring the same name: it adopts the record.
	second := newIdentity("A fake agent")
	second.UID = types.UID("object-uid-2")
	r, kube = newReconcilerFor(t, policy, second)
	for range 2 {
		if err := reconcileOnce(t, r, second); err != nil {
			t.Fatal(err)
		}
	}
	if got := get(t, kube, second).Status.AtProvider.UID; got != original || policy.minted != 1 {
		t.Fatalf("recreated object reports UID %q after %d records minted, want %q after 1", got, policy.minted, original)
	}
}

func TestObserveAfterExternalDeletionReportsTheNewIncarnation(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("A fake agent")
	r, kube := newReconcilerFor(t, policy, cr)
	for range 2 {
		if err := reconcileOnce(t, r, cr); err != nil {
			t.Fatal(err)
		}
	}
	delete(policy.records, "fake-agent")

	if err := reconcileOnce(t, r, cr); err != nil {
		t.Fatal(err)
	}
	record := policy.records["fake-agent"]
	if record == nil || record.uid != "record-uid-2" {
		t.Fatalf("record not redeclared under a new UID: %+v", record)
	}
	if got := get(t, kube, cr).Status.AtProvider.UID; got != record.uid {
		t.Fatalf("status UID = %q, want the new incarnation %q", got, record.uid)
	}
}

func TestChangedDescriptionIsDeclaredAgainWithTheSameUID(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("Before")
	r, kube := newReconcilerFor(t, policy, cr)
	for range 2 {
		if err := reconcileOnce(t, r, cr); err != nil {
			t.Fatal(err)
		}
	}
	original := policy.records["fake-agent"].uid
	stored := get(t, kube, cr)
	stored.Spec.ForProvider.Description = "After"
	if err := kube.Update(context.Background(), stored); err != nil {
		t.Fatal(err)
	}

	if err := reconcileOnce(t, r, cr); err != nil {
		t.Fatal(err)
	}
	record := policy.records["fake-agent"]
	if record.description != "After" || record.uid != original {
		t.Fatalf("record = %+v, want the new description under UID %q", record, original)
	}
	if got := get(t, kube, cr).Status.AtProvider; got.Description != "After" || got.UID != original {
		t.Fatalf("status = %+v", got)
	}
}

func TestDeleteWithheldByClaimsLeavesTheFinalizerUntilReleased(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("A fake agent")
	r, kube := newReconcilerFor(t, policy, cr)
	for range 2 {
		if err := reconcileOnce(t, r, cr); err != nil {
			t.Fatal(err)
		}
	}
	policy.records["fake-agent"].claims = 1
	if err := kube.Delete(context.Background(), get(t, kube, cr)); err != nil {
		t.Fatal(err)
	}

	for range 3 {
		// Crossplane reports a failed delete as a condition and retries, not as a reconcile error.
		if err := reconcileOnce(t, r, cr); err != nil {
			t.Fatal(err)
		}
		held := get(t, kube, cr)
		if synced := held.GetCondition(xpv2.TypeSynced); synced.Status != corev1.ConditionFalse || synced.Reason != xpv2.ReasonReconcileError {
			t.Fatalf("claim-held delete not reported as a reconcile error: %+v", synced)
		}
		if held.DeletionTimestamp == nil || len(held.Finalizers) == 0 {
			t.Fatalf("object released while claims remain: %+v", held.ObjectMeta)
		}
		if policy.records["fake-agent"] == nil {
			t.Fatal("record withdrawn while claims remain")
		}
	}

	policy.records["fake-agent"].claims = 0
	// Withdraw, then the verifying reconcile that removes the finalizer.
	for range 2 {
		if err := reconcileOnce(t, r, cr); err != nil {
			t.Fatal(err)
		}
	}
	if len(policy.records) != 0 {
		t.Fatal("record not withdrawn after the claims were released")
	}
	if err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), &v1alpha1.Identity{}); err == nil {
		t.Fatal("object still held after the record was withdrawn")
	}
}

func TestDeclarationConflictIsReportedNotAdopted(t *testing.T) {
	policy := newFakePolicyService()
	policy.records["fake-agent"] = &fakeRecord{uid: "foreign-uid", declaration: "other/declaration"}
	e := &external{policy: policy}
	cr := newIdentity("A fake agent")
	meta.SetExternalName(cr, "fake-agent")

	_, err := e.Create(context.Background(), cr)
	if status.Code(err) != codes.AlreadyExists {
		t.Fatalf("Create error = %v, want ALREADY_EXISTS", err)
	}
	if cr.Status.AtProvider.UID != "" {
		t.Fatal("recorded a UID for a record another declaration owns")
	}
}

func TestExternalNameCannotChangeAfterCreation(t *testing.T) {
	policy := newFakePolicyService()
	e := &external{policy: policy}
	cr := newIdentity("A fake agent")
	meta.SetExternalName(cr, "fake-agent")
	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	meta.SetExternalCreateSucceeded(cr, time.Now())
	if _, err := e.Observe(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	meta.SetExternalName(cr, "renamed-agent")
	if _, err := e.Observe(context.Background(), cr); err == nil {
		t.Fatal("accepted a changed external name")
	}
}
