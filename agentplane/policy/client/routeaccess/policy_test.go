package routeaccess

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
)

const testRoute = "test-provider/test-shape/test-route"

func TestGrantedOnlyThroughALiveBinding(t *testing.T) {
	caller := reader.Identity{UID: "00000000-0000-4000-8000-000000000001"}
	other := reader.Identity{UID: "00000000-0000-4000-8000-000000000002"}
	index := NewIndex()
	index.PutIdentity(caller.UID)
	index.PutIdentity(other.UID)
	if Granted(index, caller, testRoute) || Granted(nil, caller, testRoute) {
		t.Fatal("a route is granted with no binding")
	}
	set := &policypb.PolicyResourceIdentity{Name: "test-routes", Namespace: "test", Uid: "uid-test-routes"}
	index.PutPolicySet(&policypb.PolicySet{Identity: set, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: &resourcepb.ReadStoragePoolInventory{}}},
		{Permission: &resourcepb.Grant_LlmRoute{LlmRoute: &resourcepb.LlmRouteAccess{Names: []string{testRoute}}}},
	}}})
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-caller-routes", Namespace: "test"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: caller.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: set.Uid}},
		},
	})
	if !Granted(index, caller, testRoute) {
		t.Fatal("the bound route is not granted")
	}
	if Granted(index, caller, testRoute+"-other") || Granted(index, other, testRoute) {
		t.Fatal("a grant reached another route or Identity")
	}
	index.DeleteBinding("test-caller-routes")
	if Granted(index, caller, testRoute) {
		t.Fatal("a route stays granted after its binding is deleted")
	}
}
