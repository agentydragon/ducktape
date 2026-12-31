package adminaccess

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
)

func TestAdminRequiresALiveExactBindingAndNamedService(t *testing.T) {
	operator := reader.Identity{UID: "00000000-0000-4000-8000-000000000001"}
	other := reader.Identity{UID: "00000000-0000-4000-8000-000000000002"}
	index := NewIndex()
	index.PutIdentity(operator.UID)
	index.PutIdentity(other.UID)
	setUID := "00000000-0000-4000-8000-000000000003"
	history := resourcepb.AdminAccess_SERVICE_HISTORY
	index.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-admin", Uid: setUID},
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
			{Permission: &resourcepb.Grant_Admin{Admin: &resourcepb.AdminAccess{Services: []resourcepb.AdminAccess_Service{history}}}},
		}},
	})
	bind := func(name string, subject *resourcepb.Subject) {
		index.PutBinding(&policypb.PolicyBinding{
			Identity: &policypb.PolicyResourceIdentity{Name: name},
			Spec:     &resourcepb.PolicyBindingSpec{Subject: subject, PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}}},
		})
	}
	bind("test-global", &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}})
	if Granted(index, operator, history) {
		t.Fatal("allIdentities granted admin")
	}
	bind("test-exact", &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: operator.UID}}})
	if !Granted(index, operator, history) {
		t.Fatal("admin was not granted to the exact Identity for History")
	}
	if Granted(index, operator, resourcepb.AdminAccess_SERVICE_POLICY) || Granted(index, other, history) {
		t.Fatal("admin reached another service or Identity")
	}
	index.DeleteBinding("test-exact")
	if Granted(index, operator, history) {
		t.Fatal("admin survived removal of its binding")
	}
}
