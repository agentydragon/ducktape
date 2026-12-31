package rpc

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/grpc/codes"
)

func adminPolicySpec(services ...resourcepb.AdminAccess_Service) *resourcepb.PolicySetSpec {
	return &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_Admin{Admin: &resourcepb.AdminAccess{Services: services}}},
	}}
}

func TestPolicyServiceRejectsInvalidAdminServices(t *testing.T) {
	f := openPolicyFixture(t)
	for _, test := range []struct {
		name     string
		services []resourcepb.AdminAccess_Service
	}{
		{name: "empty"},
		{name: "duplicate", services: []resourcepb.AdminAccess_Service{resourcepb.AdminAccess_SERVICE_EGRESS, resourcepb.AdminAccess_SERVICE_EGRESS}},
		{name: "unspecified", services: []resourcepb.AdminAccess_Service{resourcepb.AdminAccess_SERVICE_UNSPECIFIED}},
		{name: "unknown", services: []resourcepb.AdminAccess_Service{99}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := f.provider.CreatePolicySet(t.Context(), &policypb.CreatePolicySetRequest{
				Name: "test-admin-" + test.name, Spec: adminPolicySpec(test.services...),
			})
			wantCode(t, "invalid admin service list", err, codes.InvalidArgument)
		})
	}
}

func TestPolicyServiceRequiresAnOIDCLoginForAdmin(t *testing.T) {
	f := openPolicyFixture(t)
	ctx := t.Context()
	operator, err := f.provider.CreateIdentity(ctx, testOperatorIdentityRequest())
	if err != nil {
		t.Fatal(err)
	}
	plain, err := f.provider.CreateIdentity(ctx, &policypb.CreateIdentityRequest{Name: "test-plain", Description: "test plain Identity"})
	if err != nil {
		t.Fatal(err)
	}
	operatorUID, plainUID := operator.GetIdentity().GetIdentity().GetUid(), plain.GetIdentity().GetIdentity().GetUid()
	adminSpec := adminPolicySpec(resourcepb.AdminAccess_SERVICE_HISTORY)
	admin, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: "test-admin", Spec: adminSpec})
	if err != nil {
		t.Fatal(err)
	}
	adminUID := admin.GetPolicySet().GetIdentity().GetUid()
	identity := func(uid string) *resourcepb.Subject {
		return &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: uid}}}
	}
	all := &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}
	bind := func(name, setUID string, subject *resourcepb.Subject) (*policypb.CreatePolicyBindingResponse, error) {
		return f.provider.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{
			Name: name, Spec: &resourcepb.PolicyBindingSpec{
				Subject: subject, PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}},
			},
		})
	}
	for _, test := range []struct {
		name    string
		subject *resourcepb.Subject
	}{
		{name: "non-operator", subject: identity(plainUID)},
		{name: "all-identities", subject: all},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := bind("test-admin-"+test.name, adminUID, test.subject)
			wantCode(t, "create an ineligible admin binding", err, codes.FailedPrecondition)
			set, err := f.provider.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{
				Name: "test-set-" + test.name, Spec: egressPolicySpec("test-permitted.example"),
			})
			if err != nil {
				t.Fatal(err)
			}
			setUID := set.GetPolicySet().GetIdentity().GetUid()
			binding, err := bind("test-existing-"+test.name, setUID, test.subject)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.provider.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{RecordUid: setUID, Spec: adminSpec})
			wantCode(t, "add admin to an ineligibly bound set", err, codes.FailedPrecondition)
			_, err = f.provider.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{
				RecordUid: binding.GetBinding().GetIdentity().GetUid(),
				Spec: &resourcepb.PolicyBindingSpec{
					Subject: test.subject, PolicySetRefs: []*resourcepb.SetReference{{Uid: adminUID}},
				},
			})
			wantCode(t, "update an ineligible binding to name an admin set", err, codes.FailedPrecondition)
		})
	}
	_, err = f.actions.GrantIdentityPolicyBinding(ctx, &policypb.GrantIdentityPolicyBindingRequest{
		IdentityUid: plainUID, PolicySets: []string{"test-admin"},
	})
	wantCode(t, "GrantIdentityPolicyBinding cannot give admin to a plain Identity", err, codes.FailedPrecondition)
	if _, err := bind("test-admin-operator", adminUID, identity(operatorUID)); err != nil {
		t.Fatalf("bind admin to an Identity with an OIDC login: %v", err)
	}
	if _, err := f.provider.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{
		RecordUid: adminUID, Spec: adminPolicySpec(resourcepb.AdminAccess_SERVICE_HISTORY, resourcepb.AdminAccess_SERVICE_POLICY),
	}); err != nil {
		t.Fatalf("update admin set bound only to an Identity with an OIDC login: %v", err)
	}
}
