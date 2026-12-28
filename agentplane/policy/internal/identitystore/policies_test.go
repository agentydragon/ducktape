package identitystore

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

const (
	identityUID = "11111111-1111-4111-8111-111111111111"
	setUID      = "22222222-2222-4222-8222-222222222222"
)

func serviceAccountBinding() *recordspb.PolicyBinding {
	return &recordspb.PolicyBinding{Generation: 1, Spec: &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Namespace: "tools", Name: "account"},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}},
	}}
}

func identityBinding() PolicyRecord {
	binding := serviceAccountBinding()
	binding.Spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identityUID}}}
	return PolicyRecord{
		Kind: Binding, Name: "binding", Proto: binding,
		IdentityUID: uuid.NullUUID{UUID: uuid.MustParse(identityUID), Valid: true},
	}
}

func TestBindingWritesNeedUIDPins(t *testing.T) {
	for _, accepted := range []PolicyRecord{
		{Kind: Binding, Name: "binding", Proto: serviceAccountBinding()},
		identityBinding(),
	} {
		if _, err := accepted.checkBinding(); err != nil {
			t.Errorf("checkBinding(%v) = %v", accepted.Proto, err)
		}
	}
	for name, edit := range map[string]func(*PolicyRecord, *resourcepb.PolicyBindingSpec){
		"SA with explicit false": func(record *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			record.IdentityUID = uuid.NullUUID{}
			spec.Subject = serviceAccountBinding().Spec.Subject
			spec.Subject.Selector = &resourcepb.Subject_AllIdentities{AllIdentities: false}
		},
		"all with owner pin": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			spec.Subject = &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}
		},
		"no set":    func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) { spec.PolicySetRefs = nil },
		"named set": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) { spec.PolicySetRefs[0].Name = "base" },
		"zero set UID": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			spec.PolicySetRefs[0].Uid = uuid.Nil.String()
		},
		"uppercase UID": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			spec.PolicySetRefs[0].Uid = "2222222A-2222-4222-8222-222222222222"
		},
		"named identity":   func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) { spec.Subject.GetIdentity().Name = "agent" },
		"other identity":   func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) { spec.Subject.GetIdentity().Uid = setUID },
		"identity and SA":  func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) { spec.Subject.Name = "account" },
		"unowned identity": func(record *PolicyRecord, _ *resourcepb.PolicyBindingSpec) { record.IdentityUID = uuid.NullUUID{} },
		"SA and owner": func(_ *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			spec.Subject = &resourcepb.Subject{Namespace: "tools", Name: "account"}
		},
		"no SA namespace": func(record *PolicyRecord, spec *resourcepb.PolicyBindingSpec) {
			record.IdentityUID, spec.Subject = uuid.NullUUID{}, &resourcepb.Subject{Name: "account"}
		},
		"retired condition": func(record *PolicyRecord, _ *resourcepb.PolicyBindingSpec) {
			record.Proto.(*recordspb.PolicyBinding).Status = &resourcepb.Status{Conditions: []*resourcepb.Condition{{Type: "EgressReady"}}}
		},
	} {
		record := identityBinding()
		edit(&record, record.Proto.(*recordspb.PolicyBinding).Spec)
		if _, err := record.checkBinding(); err == nil {
			t.Errorf("%s: stored %v", name, record.Proto)
		}
	}
}

func TestPolicyBindingReadChecksIdentityUIDProjection(t *testing.T) {
	uid := uuid.MustParse(identityUID)
	otherUID := uuid.MustParse(setUID)
	makeRecord := func(subject *resourcepb.Subject, storedUID uuid.NullUUID) PolicyRecord {
		return PolicyRecord{
			Kind: Binding, Name: "binding", UID: uuid.New(), IdentityUID: storedUID,
			Proto: &recordspb.PolicyBinding{Spec: &resourcepb.PolicyBindingSpec{Subject: subject}},
		}
	}
	identitySubject := func(raw string) *resourcepb.Subject {
		return &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: raw}}}
	}
	allIdentities := &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}
	serviceAccount := &resourcepb.Subject{Namespace: "tools", Name: "account"}
	for name, tc := range map[string]struct {
		record  PolicyRecord
		wantErr bool
	}{
		"identity UIDs agree":        {makeRecord(identitySubject(identityUID), uuid.NullUUID{UUID: uid, Valid: true}), false},
		"identity UID differs":       {makeRecord(identitySubject(setUID), uuid.NullUUID{UUID: uid, Valid: true}), true},
		"identity column is missing": {makeRecord(identitySubject(identityUID), uuid.NullUUID{}), true},
		"allIdentities has no UID":   {makeRecord(allIdentities, uuid.NullUUID{}), false},
		"allIdentities has a UID":    {makeRecord(allIdentities, uuid.NullUUID{UUID: uid, Valid: true}), true},
		"ServiceAccount has no UID":  {makeRecord(serviceAccount, uuid.NullUUID{}), false},
		"ServiceAccount has a UID":   {makeRecord(serviceAccount, uuid.NullUUID{UUID: otherUID, Valid: true}), true},
	} {
		t.Run(name, func(t *testing.T) {
			wire, err := proto.Marshal(tc.record.Proto)
			if err != nil {
				t.Fatal(err)
			}
			row := sqlcdb.PolicyByNameRow{
				Kind: string(tc.record.Kind), Name: tc.record.Name, UID: tc.record.UID, Revision: 1,
				IdentityUID: ownerID(tc.record.IdentityUID), Record: wire,
			}
			_, err = policyRecord(row, nil)
			if (err != nil) != tc.wantErr {
				t.Fatalf("policyRecord() error = %v, wantErr %t", err, tc.wantErr)
			}
		})
	}
}

func TestPolicyEnvironmentOwnerRequiresOneCanonicalUID(t *testing.T) {
	record := identityBinding()
	binding := record.Proto.(*recordspb.PolicyBinding)
	for _, uid := range []string{"", uuid.Nil.String(), "sandbox", "2222222A-2222-4222-8222-222222222222"} {
		binding.EnvironmentOwner = &policypb.PolicyEnvironmentOwner{Uid: uid}
		if _, err := record.storedProto(); err == nil {
			t.Errorf("accepted owner UID %q", uid)
		}
	}
	binding.EnvironmentOwner = &policypb.PolicyEnvironmentOwner{Uid: uuid.NewString()}
	if _, err := record.storedProto(); err != nil {
		t.Fatal(err)
	}
	binding.OwnerReferences = []*kubernetespb.OwnerReference{{Kind: "Sandbox", Uid: binding.EnvironmentOwner.Uid}}
	if _, err := record.storedProto(); err == nil {
		t.Fatal("accepted both owner formats")
	}
}

func TestRetiredSandboxGrantOwnership(t *testing.T) {
	refs := []*kubernetespb.OwnerReference{{ApiVersion: "agentplane.allegedly.works/v1alpha1", Kind: "Sandbox", Name: "target", Uid: uuid.NewString()}}
	binding := identityBinding()
	b := binding.Proto.(*recordspb.PolicyBinding)
	b.Labels = map[string]string{resolution.IdentityUIDLabel: identityUID}
	b.OwnerReferences = refs
	for _, record := range []PolicyRecord{
		binding,
		{Kind: Set, Name: "grant", Proto: &recordspb.PolicySet{OwnerReferences: refs}},
	} {
		if _, err := record.storedProto(); err == nil {
			t.Errorf("accepted retired owner on %s write", record.Kind)
		}
		// An old writer or a historical backfill can bypass the current write check.
		wire, err := proto.Marshal(record.Proto)
		if err != nil {
			t.Fatal(err)
		}
		row := sqlcdb.PolicyByNameRow{Kind: string(record.Kind), Name: record.Name, Record: wire, IdentityUID: ownerID(record.IdentityUID)}
		if _, err := policyRecord(row, nil); err == nil {
			t.Errorf("accepted retired owner on %s read", record.Kind)
		}
	}
	credential := PolicyRecord{Kind: Credential, Name: "credential", Proto: &recordspb.EgressCredential{OwnerReferences: refs}}
	if _, err := credential.storedProto(); err != nil {
		t.Fatalf("credential ownership changed: %v", err)
	}
	b.OwnerReferences = []*kubernetespb.OwnerReference{{Kind: "Identity", Uid: identityUID}}
	if _, err := binding.storedProto(); err != nil {
		t.Fatalf("Identity ownership changed: %v", err)
	}
}
