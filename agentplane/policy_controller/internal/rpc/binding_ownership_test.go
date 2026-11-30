package rpc

import (
	"context"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// labeledBinding is an Identity grant in the form PolicyService now writes: owned by the label alone.
func labeledBinding(name, identity string, owner *policyapi.Identity) *policyapi.PolicyBinding {
	bound := identityBinding(name, identity, nil)
	bound.Labels = map[string]string{policyapi.IdentityUIDLabel: string(owner.UID)}
	return bound
}

func bindingNames(t *testing.T, kube client.Client) []string {
	t.Helper()
	var bindings policyapi.PolicyBindingList
	if err := kube.List(context.Background(), &bindings, client.InNamespace("policies")); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, binding := range bindings.Items {
		names = append(names, binding.Name)
	}
	slices.Sort(names)
	return names
}

func TestGrantedBindingReachesReadersWithASynthesizedIdentityOwnerReference(t *testing.T) {
	identity := testIdentity("launch-a", nil)
	api, _ := fixture(t, identity, policySet("base"))
	granted, err := api["app"].GrantIdentityPolicyBinding(testContext(t), &policypb.GrantIdentityPolicyBindingRequest{
		IdentityName: "launch-a", IdentityUid: "uid-launch-a", PolicySets: []string{"base"},
	})
	if err != nil {
		t.Fatal(err)
	}
	owners := granted.GetBinding().GetOwnerReferences()
	if len(owners) != 1 || owners[0].GetKind() != "Identity" || owners[0].GetName() != "launch-a" || owners[0].GetUid() != "uid-launch-a" || owners[0].GetController() {
		t.Fatalf("owner references = %v, want one non-controller reference to the Identity", owners)
	}
}

func TestDeleteIdentityDeletesOnlyTheBindingsItOwns(t *testing.T) {
	identity := testIdentity("cascaded", nil)
	other := testIdentity("surviving", nil)
	api, kube := fixture(
		t, identity, other, policySet("base"),
		labeledBinding("cascaded-grant", "cascaded", identity),
		labeledBinding("surviving-grant", "surviving", other),
		identityBinding("operator-grant", "surviving", nil),
	)
	if _, err := api["app"].DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{Namespace: "policies", Name: "cascaded", Uid: "uid-cascaded"}); err != nil {
		t.Fatal(err)
	}
	if got, want := bindingNames(t, kube), []string{"operator-grant", "surviving-grant"}; !slices.Equal(got, want) {
		t.Fatalf("bindings after the cascade = %v, want %v", got, want)
	}
}

// A same-named successor inherits nothing: the predecessor's grant names it, is not its own, and goes with the sweep.
func TestSameNamedSuccessorInheritsNoGrantAndIsNotHeldByOne(t *testing.T) {
	predecessor := testIdentity("successor-name", nil)
	predecessor.UID = "uid-predecessor"
	successor := testIdentity("successor-name", nil)
	api, service, kube := serveFixture(t, []string{peertls.AppURI}, successor, labeledBinding("predecessor-grant", "successor-name", predecessor))
	request := &policypb.DeleteIdentityRequest{Namespace: "policies", Name: "successor-name", Uid: "uid-successor-name"}
	if _, err := api["app"].DeleteIdentity(testContext(t), request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("delete while the predecessor's grant remains: %v, want FailedPrecondition", err)
	}
	if err := service.SweepOrphanedBindings(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := bindingNames(t, kube); len(got) != 0 {
		t.Fatalf("bindings after the sweep = %v, want the predecessor's grant gone", got)
	}
	if _, err := api["app"].DeleteIdentity(testContext(t), request); err != nil {
		t.Fatalf("delete after the sweep: %v", err)
	}
}

// A crash between DeleteIdentity's commit and its cascade leaves the binding; the sweeper repairs it.
func TestSweeperRepairsACrashBetweenDeleteAndCascade(t *testing.T) {
	identity := testIdentity("crashed", nil)
	live := testIdentity("live", nil)
	_, service, kube := serveFixture(t, []string{peertls.AppURI}, identity, live,
		labeledBinding("crashed-grant", "crashed", identity), labeledBinding("live-grant", "live", live), identityBinding("operator-grant", "live", nil))
	// The commit happened; the cascade did not.
	if err := kube.Delete(context.Background(), identity); err != nil {
		t.Fatal(err)
	}
	if err := service.SweepOrphanedBindings(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := bindingNames(t, kube), []string{"live-grant", "operator-grant"}; !slices.Equal(got, want) {
		t.Fatalf("bindings after the sweep = %v, want %v", got, want)
	}
	if err := kube.Get(context.Background(), client.ObjectKeyFromObject(live), &policyapi.Identity{}); err != nil {
		t.Fatalf("sweep touched a live Identity: %v", err)
	}
}

// A grant that read the Identity before a delete creates its binding after the cascade listed; the sweeper removes it.
func TestSweeperRemovesAGrantThatRacedADelete(t *testing.T) {
	identity := testIdentity("racing", nil)
	api, service, kube := serveFixture(t, []string{peertls.AppURI}, identity, policySet("base"))
	kube.beforeCreate = func() error {
		// Between the grant's Identity read and its create, another caller deletes the Identity and cascades.
		_, err := api["app"].DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{Namespace: "policies", Name: "racing", Uid: "uid-racing"})
		return err
	}
	if _, err := api["app"].GrantIdentityPolicyBinding(testContext(t), &policypb.GrantIdentityPolicyBindingRequest{
		IdentityName: "racing", IdentityUid: "uid-racing", PolicySets: []string{"base"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := bindingNames(t, kube); len(got) != 1 {
		t.Fatalf("bindings before the sweep = %v, want the raced grant", got)
	}
	if err := service.SweepOrphanedBindings(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := bindingNames(t, kube); len(got) != 0 {
		t.Fatalf("bindings after the sweep = %v, want none", got)
	}
	if _, err := api["app"].GrantIdentityPolicyBinding(testContext(t), &policypb.GrantIdentityPolicyBindingRequest{
		IdentityName: "racing", IdentityUid: "uid-racing", PolicySets: []string{"base"},
	}); status.Code(err) != codes.NotFound {
		t.Fatalf("grant to the deleted Identity: %v, want NotFound", err)
	}
	if err := kube.Get(context.Background(), client.ObjectKey{Namespace: "policies", Name: "racing"}, &policyapi.Identity{}); !apierrors.IsNotFound(err) {
		t.Fatalf("Identity remains: %v", err)
	}
}

// Bindings created before the label carry an ownerReference; both forms count as owned until slice 4.10.
func TestBothOwnershipFormsCountAsOwnedWhenDeletingAnIdentity(t *testing.T) {
	identity := testIdentity("both-forms", nil)
	api, _ := fixture(t, identity, identityBinding("legacy-grant", "both-forms", identity), labeledBinding("labeled-grant", "both-forms", identity))
	if _, err := api["app"].DeleteIdentity(testContext(t), &policypb.DeleteIdentityRequest{Namespace: "policies", Name: "both-forms", Uid: "uid-both-forms", ValidateOnly: true}); err != nil {
		t.Fatalf("validate-only delete with owned grants in both forms: %v", err)
	}
}
