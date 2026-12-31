package identity

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const policyNamespace = "fake-policy-namespace"

type fakeRecord struct {
	uid         string
	description string
	oidcLogin   *resourcepb.OidcLogin
	// key is the idempotency key of the CreateIdentity that made the record; empty for a record another caller made.
	key    string
	claims int
}

// fakePolicyService answers the ordinary Identity RPCs as PolicyService documents them.
type fakePolicyService struct {
	records map[string]*fakeRecord
	minted  int
	deletes []*policypb.DeleteIdentityRequest
}

func newFakePolicyService() *fakePolicyService {
	return &fakePolicyService{records: map[string]*fakeRecord{}}
}

// seed makes a record that no provider created.
func (f *fakePolicyService) seed(name, description string) *fakeRecord {
	f.minted++
	record := &fakeRecord{uid: fmt.Sprintf("record-uid-%d", f.minted), description: description}
	f.records[name] = record
	return record
}

func (f *fakePolicyService) GetIdentity(_ context.Context, in *policypb.GetIdentityRequest, _ ...grpc.CallOption) (*policypb.GetIdentityResponse, error) {
	record, exists := f.records[in.GetName()]
	if !exists {
		return nil, status.Error(codes.NotFound, "Identity not found")
	}
	return &policypb.GetIdentityResponse{Identity: &policypb.Identity{
		Identity: &policypb.PolicyResourceIdentity{Namespace: policyNamespace, Name: in.GetName(), Uid: record.uid},
		Spec:     &resourcepb.IdentitySpec{Description: record.description, OidcLogin: record.oidcLogin},
	}}, nil
}

func (f *fakePolicyService) CreateIdentity(_ context.Context, in *policypb.CreateIdentityRequest, _ ...grpc.CallOption) (*policypb.CreateIdentityResponse, error) {
	record, exists := f.records[in.GetName()]
	switch {
	case exists && (in.GetIdempotencyKey() == "" || record.key != in.GetIdempotencyKey()):
		return nil, status.Error(codes.AlreadyExists, "an Identity of that name exists")
	case exists && (record.description != in.GetDescription() || !proto.Equal(record.oidcLogin, in.GetOidcLogin())):
		return nil, status.Error(codes.AlreadyExists, "this idempotency_key created another request")
	case !exists:
		f.minted++
		record = &fakeRecord{
			uid: fmt.Sprintf("record-uid-%d", f.minted), description: in.GetDescription(),
			oidcLogin: proto.CloneOf(in.GetOidcLogin()), key: in.GetIdempotencyKey(),
		}
		f.records[in.GetName()] = record
	}
	return &policypb.CreateIdentityResponse{Identity: &policypb.Identity{
		Identity: &policypb.PolicyResourceIdentity{Namespace: policyNamespace, Name: in.GetName(), Uid: record.uid},
	}}, nil
}

func (f *fakePolicyService) DeleteIdentity(_ context.Context, in *policypb.DeleteIdentityRequest, _ ...grpc.CallOption) (*policypb.DeleteIdentityResponse, error) {
	f.deletes = append(f.deletes, in)
	record, exists := f.records[in.GetName()]
	switch {
	case in.GetNamespace() != policyNamespace || !exists:
		return nil, status.Error(codes.NotFound, "Identity not found")
	case record.uid != in.GetUid():
		return nil, status.Error(codes.Aborted, "Identity changed")
	case record.claims > 0:
		return nil, status.Error(codes.FailedPrecondition, "Identity has claims")
	}
	delete(f.records, in.GetName())
	return &policypb.DeleteIdentityResponse{}, nil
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

// settle reconciles enough times for a create, the Observe that learns the UID, and a verifying pass.
func settle(t *testing.T, r *managed.Reconciler, cr *v1alpha1.Identity) {
	t.Helper()
	for range 3 {
		if err := reconcileOnce(t, r, cr); err != nil {
			t.Fatal(err)
		}
	}
}

func syncedFalse(t *testing.T, stored *v1alpha1.Identity) {
	t.Helper()
	if synced := stored.GetCondition(xpv2.TypeSynced); synced.Status != corev1.ConditionFalse || synced.Reason != xpv2.ReasonReconcileError {
		t.Fatalf("not reported as a reconcile error: %+v", synced)
	}
}

func TestCreateCreatesTheRecordAndReportsItsOwnUID(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("A fake agent")
	r, kube := newReconcilerFor(t, policy, cr)

	settle(t, r, cr)
	stored := get(t, kube, cr)
	if got := meta.GetExternalName(stored); got != "fake-agent" {
		t.Fatalf("external name = %q, want the object name", got)
	}
	record := policy.records["fake-agent"]
	if record == nil || record.key != "crossplane-provider-agentplane/object-uid-1" || record.description != "A fake agent" || policy.minted != 1 {
		t.Fatalf("record = %+v after %d minted", record, policy.minted)
	}
	if got := stored.Status.AtProvider.UID; got != record.uid || got == string(stored.UID) {
		t.Fatalf("status UID = %q, want the record UID %q, not metadata.uid", got, record.uid)
	}
	if synced := stored.GetCondition(xpv2.TypeSynced); synced.Status != corev1.ConditionTrue {
		t.Fatalf("synced = %+v", synced)
	}
}

func TestCreateAfterACrashBeforeItsResultWasRecordedMakesNoSecondRecord(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("A fake agent")
	// The record exists, made by this object's key; Crossplane never recorded that Create succeeded.
	policy.records["fake-agent"] = &fakeRecord{uid: "record-uid-1", description: "A fake agent", key: "crossplane-provider-agentplane/object-uid-1"}
	policy.minted = 1
	meta.SetExternalName(cr, "fake-agent")
	meta.SetExternalCreatePending(cr, time.Now())
	r, kube := newReconcilerFor(t, policy, cr)

	settle(t, r, cr)
	if got := get(t, kube, cr).Status.AtProvider.UID; got != "record-uid-1" || policy.minted != 1 {
		t.Fatalf("status UID = %q after %d minted, want the existing record and no other", got, policy.minted)
	}
}

func TestRecordOfAnotherCallerIsReportedNotAdoptedOrDeleted(t *testing.T) {
	policy := newFakePolicyService()
	foreign := policy.seed("fake-agent", "Another caller's agent")
	cr := newIdentity("A fake agent")
	r, kube := newReconcilerFor(t, policy, cr)

	settle(t, r, cr)
	stored := get(t, kube, cr)
	syncedFalse(t, stored)
	if stored.Status.AtProvider.UID != "" || policy.records["fake-agent"] != foreign || foreign.description != "Another caller's agent" {
		t.Fatalf("adopted or changed another caller's record: status %+v, record %+v", stored.Status.AtProvider, policy.records["fake-agent"])
	}

	if err := kube.Delete(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
	settle(t, r, cr)
	if err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), &v1alpha1.Identity{}); err == nil {
		t.Fatal("object still held after deletion")
	}
	if policy.records["fake-agent"] != foreign || len(policy.deletes) != 0 {
		t.Fatalf("deleting the conflicting object deleted the other caller's record: %d deletes", len(policy.deletes))
	}
}

func TestRecordReplacedByAnotherCallerIsReportedAndNeverDeleted(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("A fake agent")
	r, kube := newReconcilerFor(t, policy, cr)
	settle(t, r, cr)
	delete(policy.records, "fake-agent")
	replacement := policy.seed("fake-agent", "A fake agent")

	if err := reconcileOnce(t, r, cr); err != nil {
		t.Fatal(err)
	}
	stored := get(t, kube, cr)
	syncedFalse(t, stored)
	if err := kube.Delete(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
	settle(t, r, cr)
	if err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), &v1alpha1.Identity{}); err == nil {
		t.Fatal("object still held after deletion")
	}
	if policy.records["fake-agent"] != replacement || len(policy.deletes) != 0 {
		t.Fatalf("deleted a record this object did not create: %d deletes", len(policy.deletes))
	}
}

func TestRecordDeletedByAnotherCallerIsReportedNotRecreated(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("A fake agent")
	r, kube := newReconcilerFor(t, policy, cr)
	settle(t, r, cr)
	delete(policy.records, "fake-agent")

	if err := reconcileOnce(t, r, cr); err != nil {
		t.Fatal(err)
	}
	syncedFalse(t, get(t, kube, cr))
	if len(policy.records) != 0 || policy.minted != 1 {
		t.Fatalf("recreated a record under a new UID: %d records, %d minted", len(policy.records), policy.minted)
	}
}

func TestChangedDescriptionIsRefusedAndTheRecordIsLeftAlone(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("Before")
	r, kube := newReconcilerFor(t, policy, cr)
	settle(t, r, cr)
	original := policy.records["fake-agent"].uid
	stored := get(t, kube, cr)
	stored.Spec.ForProvider.Description = "After"
	if err := kube.Update(context.Background(), stored); err != nil {
		t.Fatal(err)
	}

	if err := reconcileOnce(t, r, cr); err != nil {
		t.Fatal(err)
	}
	syncedFalse(t, get(t, kube, cr))
	if record := policy.records["fake-agent"]; record.description != "Before" || record.uid != original || policy.minted != 1 {
		t.Fatalf("record = %+v after %d minted, want it untouched", record, policy.minted)
	}
}

func TestOperatorLoginIsPassedOnCreateAndChangesAreRefused(t *testing.T) {
	operator := &v1alpha1.OperatorLogin{Issuer: "https://login.test.example", Subject: "test-subject"}
	want := &resourcepb.OidcLogin{Issuer: operator.Issuer, Subject: operator.Subject}
	for _, tt := range []struct {
		name  string
		login *v1alpha1.OperatorLogin
	}{
		{"changed issuer", &v1alpha1.OperatorLogin{Issuer: "https://other.test.example", Subject: operator.Subject}},
		{"changed subject", &v1alpha1.OperatorLogin{Issuer: operator.Issuer, Subject: "test-other-subject"}},
		{"removed login", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			policy := newFakePolicyService()
			cr := newIdentity("Test operator")
			cr.Spec.ForProvider.OperatorLogin = operator
			r, kube := newReconcilerFor(t, policy, cr)
			settle(t, r, cr)
			record := policy.records[cr.Name]
			if record == nil || !proto.Equal(record.oidcLogin, want) {
				t.Fatalf("created record = %+v, want login %v", record, want)
			}
			stored := get(t, kube, cr)
			if synced := stored.GetCondition(xpv2.TypeSynced); synced.Status != corev1.ConditionTrue {
				t.Fatalf("Identity with unchanged login is not synced: %+v", synced)
			}
			stored.Spec.ForProvider.OperatorLogin = tt.login
			if err := kube.Update(t.Context(), stored); err != nil {
				t.Fatal(err)
			}
			if err := reconcileOnce(t, r, cr); err != nil {
				t.Fatal(err)
			}
			syncedFalse(t, get(t, kube, cr))
			if got := policy.records[cr.Name]; got != record || !proto.Equal(got.oidcLogin, want) || policy.minted != 1 {
				t.Fatalf("changed login altered record: %+v after %d minted", got, policy.minted)
			}
		})
	}
}

func TestDeleteWithheldByClaimsLeavesTheFinalizerUntilReleased(t *testing.T) {
	policy := newFakePolicyService()
	cr := newIdentity("A fake agent")
	r, kube := newReconcilerFor(t, policy, cr)
	settle(t, r, cr)
	record := policy.records["fake-agent"]
	record.claims = 1
	if err := kube.Delete(context.Background(), get(t, kube, cr)); err != nil {
		t.Fatal(err)
	}

	for range 3 {
		// Crossplane reports a failed delete as a condition and retries, not as a reconcile error.
		if err := reconcileOnce(t, r, cr); err != nil {
			t.Fatal(err)
		}
		held := get(t, kube, cr)
		syncedFalse(t, held)
		if held.DeletionTimestamp == nil || len(held.Finalizers) == 0 {
			t.Fatalf("object released while claims remain: %+v", held.ObjectMeta)
		}
		if policy.records["fake-agent"] != record {
			t.Fatal("record deleted while claims remain")
		}
	}

	record.claims = 0
	// Delete, then the verifying reconcile that removes the finalizer.
	for range 2 {
		if err := reconcileOnce(t, r, cr); err != nil {
			t.Fatal(err)
		}
	}
	if len(policy.records) != 0 {
		t.Fatal("record not deleted after the claims were released")
	}
	if last := policy.deletes[len(policy.deletes)-1]; last.GetNamespace() != policyNamespace || last.GetUid() != record.uid {
		t.Fatalf("delete request = %v, want the policy namespace and the recorded UID", last)
	}
	if err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), &v1alpha1.Identity{}); err == nil {
		t.Fatal("object still held after the record was deleted")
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
