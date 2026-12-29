package modelaccess

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
)

const testModel = "test-provider/test-shape/test-model"

func TestGrantedOnlyThroughALiveBinding(t *testing.T) {
	caller := reader.Identity{UID: "00000000-0000-4000-8000-000000000001"}
	other := reader.Identity{UID: "00000000-0000-4000-8000-000000000002"}
	index := NewIndex()
	index.PutIdentity(caller.UID)
	index.PutIdentity(other.UID)
	if Granted(index, caller, testModel) || Granted(nil, caller, testModel) {
		t.Fatal("a model is granted with no binding")
	}
	set := &policypb.PolicyResourceIdentity{Name: "test-models", Namespace: "test", Uid: "uid-test-models"}
	index.PutPolicySet(&policypb.PolicySet{Identity: set, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: &resourcepb.ReadStoragePoolInventory{}}},
		{Permission: &resourcepb.Grant_Model{Model: &resourcepb.ModelAccess{Names: []string{testModel}}}},
	}}})
	index.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-caller-models", Namespace: "test"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: caller.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: set.Uid}},
		},
	})
	if !Granted(index, caller, testModel) {
		t.Fatal("the bound model is not granted")
	}
	if Granted(index, caller, testModel+"-other") || Granted(index, other, testModel) {
		t.Fatal("a grant reached another model or Identity")
	}
	index.DeleteBinding("test-caller-models")
	if Granted(index, caller, testModel) {
		t.Fatal("a model stays granted after its binding is deleted")
	}
}
