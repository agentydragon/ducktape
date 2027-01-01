package identitystore

import (
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	identityUID = "11111111-1111-4111-8111-111111111111"
	setUID      = "22222222-2222-4222-8222-222222222222"
)

func bindingOf(subject *resourcepb.Subject) *recordspb.PolicyBinding {
	return &recordspb.PolicyBinding{Generation: 1, Spec: &resourcepb.PolicyBindingSpec{
		Subject:       subject,
		PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}},
	}}
}

func identityBinding() PolicyRecord {
	return PolicyRecord{
		Kind: Binding, Name: "binding",
		Proto:       bindingOf(&resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identityUID}}}),
		IdentityUID: uuid.NullUUID{UUID: uuid.MustParse(identityUID), Valid: true},
	}
}

func TestBindingWritesNeedUIDPins(t *testing.T) {
	for _, accepted := range []PolicyRecord{
		{Kind: Binding, Name: "binding", Proto: bindingOf(&resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}})},
		identityBinding(),
	} {
		if err := accepted.checkBinding(); err != nil {
			t.Errorf("checkBinding(%v) = %v", accepted.Proto, err)
		}
	}
	for name, edit := range map[string]func(*PolicyRecord, *resourcepb.PolicyBindingSpec){
		"all with explicit false": func(record *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			record.IdentityUID = uuid.NullUUID{}
			spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: false}}
		},
		"no subject": func(record *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			record.IdentityUID, spec.Subject = uuid.NullUUID{}, nil
		},
		"all with owner pin": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}
		},
		"no set": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) { spec.PolicySetRefs = nil },
		"named set": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			spec.PolicySetRefs[0].ProtoReflect().SetUnknown([]byte{0x0a, 1, 120})
		},
		"zero set UID": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			spec.PolicySetRefs[0].Uid = uuid.Nil.String()
		},
		"uppercase UID": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			spec.PolicySetRefs[0].Uid = "2222222A-2222-4222-8222-222222222222"
		},
		"named identity": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			spec.Subject.GetIdentity().ProtoReflect().SetUnknown([]byte{0x0a, 1, 'x'})
		},
		"other identity":   func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) { spec.Subject.GetIdentity().Uid = setUID },
		"unowned identity": func(record *PolicyRecord, _ *resourcepb.PolicyBindingSpec) { record.IdentityUID = uuid.NullUUID{} },
		"retired condition": func(record *PolicyRecord, _ *resourcepb.PolicyBindingSpec) {
			record.Proto.(*recordspb.PolicyBinding).Status = &resourcepb.Status{Conditions: []*resourcepb.Condition{{Type: "EgressReady"}}}
		},
	} {
		record := identityBinding()
		edit(&record, record.Proto.(*recordspb.PolicyBinding).Spec)
		if err := record.checkBinding(); err == nil {
			t.Errorf("%s: stored %v", name, record.Proto)
		}
	}
}

// A record that still carries a retired owner field must not be stored as an unowned grant.
func TestARetiredOwnerFieldIsRefused(t *testing.T) {
	owner := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), []byte(uuid.NewString()))
	for _, field := range []protowire.Number{3, 7} {
		record := identityBinding()
		if err := record.checkMessage(); err != nil {
			t.Fatalf("refused without the retired field: %v", err)
		}
		record.Proto.ProtoReflect().SetUnknown(protowire.AppendBytes(protowire.AppendTag(nil, field, protowire.BytesType), owner))
		if err := record.checkMessage(); err == nil {
			t.Errorf("accepted retired field %d", field)
		}
	}
}
