package policy

import (
	"context"
	"slices"
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type referenceService struct {
	policypb.PolicyServiceClient
	grant       *resourcepb.ServiceAccountGrantSpec
	identities  map[string]string
	policySets  map[string]string
	credentials map[string]string
	roleSets    map[string]string
	lookupErr   map[string]error
	lookups     map[string]int
}

func (f *referenceService) lookup(kind, name string, values map[string]string) (string, error) {
	if f.lookups == nil {
		f.lookups = make(map[string]int)
	}
	key := kind + "/" + name
	f.lookups[key]++
	if err := f.lookupErr[key]; err != nil {
		return "", err
	}
	uid, ok := values[name]
	if !ok {
		return "", status.Error(codes.NotFound, "not found")
	}
	return uid, nil
}

func (f *referenceService) GetIdentity(_ context.Context, in *policypb.GetIdentityRequest, _ ...grpc.CallOption) (*policypb.GetIdentityResponse, error) {
	uid, err := f.lookup("identity", in.GetName(), f.identities)
	if err != nil {
		return nil, err
	}
	return &policypb.GetIdentityResponse{Identity: &policypb.Identity{
		Identity: &policypb.PolicyResourceIdentity{Name: in.GetName(), Uid: uid},
	}}, nil
}

func (f *referenceService) GetPolicySet(_ context.Context, in *policypb.GetPolicySetRequest, _ ...grpc.CallOption) (*policypb.GetPolicySetResponse, error) {
	uid, err := f.lookup("policySet", in.GetName(), f.policySets)
	if err != nil {
		return nil, err
	}
	return &policypb.GetPolicySetResponse{PolicySet: &policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: in.GetName(), Uid: uid},
	}}, nil
}

func (f *referenceService) GetEgressCredential(_ context.Context, in *policypb.GetEgressCredentialRequest, _ ...grpc.CallOption) (*policypb.GetEgressCredentialResponse, error) {
	uid, err := f.lookup("credential", in.GetName(), f.credentials)
	if err != nil {
		return nil, err
	}
	return &policypb.GetEgressCredentialResponse{Record: &policypb.EgressCredential{
		Identity: &policypb.PolicyResourceIdentity{Name: in.GetName(), Uid: uid},
	}}, nil
}

func (f *referenceService) GetKubernetesRoleSet(_ context.Context, in *policypb.GetKubernetesRoleSetRequest, _ ...grpc.CallOption) (*policypb.GetKubernetesRoleSetResponse, error) {
	uid, err := f.lookup("roleSet", in.GetName(), f.roleSets)
	if err != nil {
		return nil, err
	}
	return &policypb.GetKubernetesRoleSetResponse{Record: &policypb.KubernetesRoleSet{
		Identity: &policypb.PolicyResourceIdentity{Name: in.GetName(), Uid: uid},
	}}, nil
}

func (f *referenceService) GetServiceAccountGrant(context.Context, *policypb.GetServiceAccountGrantRequest, ...grpc.CallOption) (*policypb.GetServiceAccountGrantResponse, error) {
	return &policypb.GetServiceAccountGrantResponse{Record: &policypb.ServiceAccountGrant{Spec: f.grant}}, nil
}

func TestResolveReferenceUIDPolicies(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name        string
		previous    string
		present     bool
		policy      v1alpha1.ReferencePolicy
		lookupUID   string
		lookupErr   error
		wantUID     string
		wantErr     bool
		wantLookups int
	}{
		{
			name:      "new target resolves once",
			lookupUID: "target-uid", wantUID: "target-uid", wantLookups: 1,
		},
		{
			name:      "new missing target returns not found for retry",
			lookupErr: status.Error(codes.NotFound, "missing"), wantErr: true, wantLookups: 1,
		},
		{
			name:     "stored zero is pinned by default",
			previous: unresolvedUID, present: true, wantUID: unresolvedUID,
		},
		{
			name:     "Always may adopt a later target",
			previous: unresolvedUID, present: true, policy: v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways},
			lookupUID: "target-uid", wantUID: "target-uid", wantLookups: 1,
		},
		{
			name:     "IfNotPresent keeps an existing incarnation",
			previous: "old-uid", present: true, lookupUID: "new-uid", wantUID: "old-uid",
		},
		{
			name:     "Always resolves a replacement incarnation",
			previous: "old-uid", present: true, policy: v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways},
			lookupUID: "new-uid", wantUID: "new-uid", wantLookups: 1,
		},
		{
			name:     "Always preserves the stored pin when target is missing",
			previous: "old-uid", present: true, policy: v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways},
			lookupErr: status.Error(codes.NotFound, "missing"), wantUID: "old-uid", wantLookups: 1,
		},
		{
			name:     "Always retries temporary lookup errors",
			previous: "old-uid", present: true, policy: v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways},
			lookupErr: status.Error(codes.Unavailable, "temporarily unavailable"), wantErr: true, wantLookups: 1,
		},
		{
			name:   "unsupported policy is rejected",
			policy: v1alpha1.ReferencePolicy{Resolve: "Sometimes"}, wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			got, err := resolveReferenceUID(ctx, "target", tt.previous, tt.present, tt.policy, func(context.Context, string) (string, error) {
				calls++
				return tt.lookupUID, tt.lookupErr
			})
			if (err != nil) != tt.wantErr || got != tt.wantUID || calls != tt.wantLookups {
				t.Fatalf("resolveReferenceUID() = %q, %v after %d lookups; want %q, error=%v after %d lookups", got, err, calls, tt.wantUID, tt.wantErr, tt.wantLookups)
			}
		})
	}
}

func TestResolveNamedUIDsDeduplicatesAndRejectsUnusedExplicitPins(t *testing.T) {
	ctx := context.Background()
	service := &referenceService{policySets: map[string]string{"access": "policy-set-1"}}
	policy := v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways}
	got, err := resolveNamedUIDs(
		ctx,
		[]string{"access", "access"},
		nil,
		nil,
		map[string]v1alpha1.ReferencePolicy{"access": policy},
		"policySets",
		policySetUID(service),
	)
	if err != nil {
		t.Fatal(err)
	}
	if got["access"] != "policy-set-1" || service.lookups["policySet/access"] != 1 {
		t.Fatalf("resolved UIDs %v after lookups %v, want one lookup and policy-set-1", got, service.lookups)
	}

	if _, err := resolveNamedUIDs(ctx, []string{"access"}, nil, map[string]string{"removed": "old-uid"}, nil, "policySets", policySetUID(service)); err == nil {
		t.Fatal("unused explicit UID map key was silently dropped")
	}
}

func TestBindingDesiredResolvesAndPinsReferences(t *testing.T) {
	ctx := context.Background()
	service := &referenceService{
		identities: map[string]string{"agent": "identity-1"},
		policySets: map[string]string{"access": "policy-set-1"},
	}
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "agent"}}, PolicySets: []string{"access"},
	}}}
	got, err := bindingDesired(ctx, service, cr, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Uid: "identity-1"}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: "policy-set-1"}},
	}
	if !proto.Equal(got, want) {
		t.Fatalf("resolved binding = %v, want %v", got, want)
	}

	service.identities["agent"] = "identity-replacement"
	service.policySets["access"] = "policy-set-replacement"
	got, err = bindingDesired(ctx, service, cr, want)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got, want) {
		t.Fatalf("IfNotPresent changed stored pins: %v, want %v", got, want)
	}
	if service.lookups["identity/agent"] != 1 || service.lookups["policySet/access"] != 1 {
		t.Fatalf("IfNotPresent repeated lookups: %v", service.lookups)
	}

	cr.Spec.ReferencePolicies = &v1alpha1.PolicyBindingReferencePolicies{
		Identity:   &v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways},
		PolicySets: map[string]v1alpha1.ReferencePolicy{"access": {Resolve: v1alpha1.ReferenceResolveAlways}},
	}
	got, err = bindingDesired(ctx, service, cr, want)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetSubject().GetIdentity().GetUid() != "identity-replacement" || got.GetPolicySetRefs()[0].GetUid() != "policy-set-replacement" {
		t.Fatalf("Always did not resolve replacements: %v", got)
	}
}

func TestBindingAlwaysMigratesAndReconcilesByUID(t *testing.T) {
	ctx := context.Background()
	service := &referenceService{identities: map[string]string{"agent": "i"}, policySets: map[string]string{"one": "a", "two": "b"}}
	always := v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways}
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{
		ForProvider:       v1alpha1.PolicyBindingParameters{Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "agent"}}, PolicySets: []string{"two", "one", "two"}},
		ReferencePolicies: &v1alpha1.PolicyBindingReferencePolicies{Identity: &always, PolicySets: map[string]v1alpha1.ReferencePolicy{"one": always, "two": always}},
	}}
	previous := &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "agent", Uid: "old"}}, PolicySetRefs: []*resourcepb.SetReference{{Name: "one", Uid: "a"}, {Name: "two", Uid: "b"}}}
	want := &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Uid: "i"}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: "b"}, {Uid: "a"}, {Uid: "b"}}}
	for _, before := range []*resourcepb.PolicyBindingSpec{nil, previous, want} {
		got, err := bindingDesired(ctx, service, cr, before)
		if err != nil || !proto.Equal(got, want) {
			t.Fatalf("resolve %v: %v, %v", before, got, err)
		}
	}
	delete(service.policySets, "one")
	if _, err := bindingDesired(ctx, service, cr, want); status.Code(err) != codes.NotFound {
		t.Fatalf("missing set: %v", err)
	}
	service.policySets["one"] = "replacement"
	got, err := bindingDesired(ctx, service, cr, want)
	if err != nil || got.PolicySetRefs[1].Uid != "replacement" {
		t.Fatalf("Always: %v, %v", got, err)
	}
	delete(cr.Spec.ReferencePolicies.PolicySets, "one")
	got, err = bindingDesired(ctx, service, cr, want)
	if err != nil || !proto.Equal(got, want) {
		t.Fatalf("switch to IfNotPresent lost the observed set: %v, %v", got, err)
	}
	cr.Status.PolicySetNames = nil
	if _, err := bindingDesired(ctx, service, cr, want); err == nil {
		t.Fatal("switch to IfNotPresent adopted a replacement set")
	}
	cr.Spec.ReferencePolicies.PolicySets["one"] = always
	cr.Spec.ReferencePolicies.Identity = nil
	service.identities["agent"] = "successor"
	got, err = bindingDesired(ctx, service, cr, want)
	if err != nil || got.Subject.Identity.Uid != "i" {
		t.Fatalf("switch to IfNotPresent lost the observed Identity: %v, %v", got, err)
	}
	cr.Status.IdentityNames = nil
	if _, err := bindingDesired(ctx, service, cr, want); err == nil {
		t.Fatal("switch to IfNotPresent adopted a replacement Identity")
	}
}

func TestBindingExplicitUIDsNeedNoNames(t *testing.T) {
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject:       policyapi.Subject{Identity: &policyapi.IdentityRef{UID: "i"}},
		PolicySetRefs: []policyapi.SetReference{{UID: "b"}, {UID: "a"}},
	}}}
	service := &referenceService{}
	got, err := bindingDesired(context.Background(), service, cr, nil)
	want := &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Uid: "i"}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: "b"}, {Uid: "a"}}}
	if err != nil || !proto.Equal(got, want) || len(service.lookups) != 0 {
		t.Fatalf("direct refs: %v, %v, %v", got, err, service.lookups)
	}
	cr.Spec.ForProvider.PolicySets = []string{"other"}
	if _, err := bindingDesired(context.Background(), service, cr, want); err == nil {
		t.Fatal("accepted contradictory declarations")
	}
}

func TestBindingDesiredHonorsExplicitPinsAndRejectsMissingTargets(t *testing.T) {
	ctx := context.Background()
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject:    policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "agent", UID: "identity-explicit"}},
		PolicySets: []string{"access"}, PolicySetUIDs: map[string]string{"access": "set-explicit"},
	}}}
	previous := &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "agent", Uid: "identity-old"}},
		PolicySetRefs: []*resourcepb.SetReference{{Name: "access", Uid: "set-old"}},
	}
	got, err := bindingDesired(ctx, &referenceService{identities: map[string]string{"agent": "identity-explicit"}, policySets: map[string]string{"access": "set-explicit"}}, cr, previous)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetSubject().GetIdentity().GetUid() != "identity-explicit" || got.GetPolicySetRefs()[0].GetUid() != "set-explicit" {
		t.Fatalf("explicit pins did not replace stored pins: %v", got)
	}

	cr.Spec.ReferencePolicies = &v1alpha1.PolicyBindingReferencePolicies{
		Identity: &v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways},
	}
	if _, err := bindingDesired(ctx, &referenceService{}, cr, previous); err == nil {
		t.Fatal("explicit identity UID with Always unexpectedly resolved")
	}

	missing := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "not-created"}}, PolicySets: []string{"also-not-created"},
	}}}
	if _, err := bindingDesired(ctx, &referenceService{}, missing, nil); status.Code(err) != codes.NotFound {
		t.Fatalf("missing new reference error = %v, want NotFound for retry", err)
	}
}

func TestBindingDesiredPreservesDuplicateSetNames(t *testing.T) {
	service := &referenceService{policySets: map[string]string{"access": "set-access", "write": "set-write"}}
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject:    policyapi.Subject{Namespace: "team", Name: "agent"},
		PolicySets: []string{"access", "write", "access"},
	}}}
	got, err := bindingDesired(context.Background(), service, cr, nil)
	want := []*resourcepb.SetReference{{Uid: "set-access"}, {Uid: "set-write"}, {Uid: "set-access"}}
	if err != nil || len(got.GetPolicySetRefs()) != len(want) {
		t.Fatalf("resolved references = %v, %v", got.GetPolicySetRefs(), err)
	}
	for i, ref := range want {
		if !proto.Equal(got.GetPolicySetRefs()[i], ref) {
			t.Fatalf("reference %d = %v, want %v", i, got.GetPolicySetRefs()[i], ref)
		}
	}
	if service.lookups["policySet/access"] != 1 || service.lookups["policySet/write"] != 1 {
		t.Fatalf("duplicate declaration caused repeated lookups: %v", service.lookups)
	}
}

func TestBindingDoesNotLookUpAmbiguousStoredReferences(t *testing.T) {
	ctx := context.Background()
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject: policyapi.Subject{Namespace: "team", Name: "agent"}, PolicySets: []string{"access"},
	}}}
	service := &referenceService{policySets: map[string]string{"access": "replacement"}}
	for _, refs := range [][]*resourcepb.SetReference{
		nil,
		{{Name: "access"}},
		{{Name: "access", Uid: "first"}, {Name: "access", Uid: "second"}},
	} {
		previous := &resourcepb.PolicyBindingSpec{PolicySetRefs: refs}
		if err := addLegacyProjection(previous, []*resourcepb.SetReference{{Name: "access", Uid: "legacy"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := bindingDesired(ctx, service, cr, previous); err == nil || len(service.lookups) != 0 {
			t.Fatalf("stored refs %v led to error %v and lookups %v, want refusal without lookup", refs, err, service.lookups)
		}
	}
	cr.Spec.ForProvider.PolicySetRefs = []policyapi.SetReference{{Name: "access", UID: "explicit"}}
	service.policySets["access"] = "explicit"
	got, err := bindingDesired(ctx, service, cr, &resourcepb.PolicyBindingSpec{})
	if err != nil || got.GetPolicySetRefs()[0].GetUid() != "explicit" {
		t.Fatalf("explicit repair = %v, %v", got, err)
	}
}

func TestPolicySetDesiredResolvesCredentialReferences(t *testing.T) {
	ctx := context.Background()
	cr := &v1alpha1.PolicySet{Spec: v1alpha1.PolicySetSpec{ForProvider: policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
		Type: "egress", Hosts: []string{"api.example.test"}, CredentialRef: &policyapi.CredentialRef{Name: "api-token"},
	}}}}}
	service := &referenceService{credentials: map[string]string{"api-token": "credential-1"}}
	got, err := policySetDesired(ctx, service, cr, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{
		Type: "egress", Hosts: []string{"api.example.test"}, CredentialRef: &resourcepb.CredentialRef{Name: "api-token", Uid: "credential-1"},
	}}}
	if !proto.Equal(got, want) {
		t.Fatalf("resolved PolicySet = %v, want %v", got, want)
	}

	cr.Spec.ForProvider.Rules[0].CredentialRef.UID = "credential-explicit"
	got, err = policySetDesired(ctx, service, cr, want)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetRules()[0].GetCredentialRef().GetUid() != "credential-explicit" {
		t.Fatalf("explicit credential UID did not replace stored pin: %v", got)
	}
	cr.Spec.ReferencePolicies = &v1alpha1.PolicySetReferencePolicies{
		Credentials: map[string]v1alpha1.ReferencePolicy{"api-token": {Resolve: v1alpha1.ReferenceResolveAlways}},
	}
	if _, err := policySetDesired(ctx, service, cr, want); err == nil {
		t.Fatal("explicit credential UID with Always unexpectedly resolved")
	}
}

func TestServiceAccountGrantDesiredResolvesRoleSets(t *testing.T) {
	ctx := context.Background()
	cr := &v1alpha1.ServiceAccountGrant{Spec: v1alpha1.ServiceAccountGrantSpec{ForProvider: v1alpha1.ServiceAccountGrantParameters{
		ServiceAccount: policyapi.ServiceAccountTarget{Namespace: "team", Name: "reader"}, RoleSets: []string{"read"},
	}}}
	service := &referenceService{roleSets: map[string]string{"read": "role-set-1"}}
	ops := serviceAccountGrantOperations(service)
	got, err := ops.Desired(ctx, cr, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := &resourcepb.ServiceAccountGrantSpec{
		ServiceAccount: &resourcepb.ServiceAccountTarget{Namespace: "team", Name: "reader"},
		RoleSetRefs:    []*resourcepb.SetReference{{Name: "read", Uid: "role-set-1"}},
	}
	if !proto.Equal(got, want) {
		t.Fatalf("resolved grant = %v, want %v", got, want)
	}

	service.grant = proto.CloneOf(want)
	if err := addLegacyProjection(service.grant, want.RoleSetRefs); err != nil {
		t.Fatal(err)
	}
	observed, err := ops.Get(ctx, "grant", "")
	if err != nil || !proto.Equal(observed.Spec, want) {
		t.Fatalf("observed grant = %v, %v, want %v", observed.Spec, err, want)
	}

	// After storage migration only the UID survives. Status loss must
	// force fresh verification against that UID before following edits.
	observed.Spec.RoleSetRefs[0].Name = ""
	cr.Status.RoleSetNames = nil
	if _, err := ops.Desired(ctx, cr, observed.Spec); err != nil {
		t.Fatal(err)
	}
	service.roleSets["read"] = "replacement"
	service.roleSets["write"] = "role-set-2"
	cr.Spec.ForProvider.RoleSets = []string{"write", "read"}
	got, err = ops.Desired(ctx, cr, observed.Spec)
	want.RoleSetRefs = []*resourcepb.SetReference{{Uid: "role-set-2"}, {Uid: "role-set-1"}}
	if err != nil || !proto.Equal(got, want) || service.lookups["roleSet/read"] != 2 {
		t.Fatalf("adding a role set changed the stored pin or order: %v, %v, lookups %v", got, err, service.lookups)
	}

	cr.Status.RoleSetNames = nil
	if _, err := ops.Desired(ctx, cr, got); err == nil {
		t.Fatal("lost status adopted a replacement RoleSet")
	}
	cr.Spec.ReferencePolicies = &v1alpha1.ServiceAccountGrantReferencePolicies{
		RoleSets: map[string]v1alpha1.ReferencePolicy{"read": {Resolve: v1alpha1.ReferenceResolveAlways}},
	}
	got, err = ops.Desired(ctx, cr, got)
	want.RoleSetRefs[1].Uid = "replacement"
	if err != nil || !proto.Equal(got, want) {
		t.Fatalf("Always resolved grant = %v, %v, want %v", got, err, want)
	}
}

func TestCrossplaneProjectionPreservesReferenceOrderAndDuplicates(t *testing.T) {
	params := v1alpha1.PolicyBindingParameters{
		PolicySets:    []string{"second", "first", "second"},
		PolicySetUIDs: map[string]string{"second": "uid-second", "first": "uid-first"},
		PolicySetRefs: []policyapi.SetReference{
			{Name: "second", UID: "uid-second"}, {Name: "first", UID: "uid-first"}, {Name: "second", UID: "uid-second"},
		},
	}
	if err := params.ProjectReferences(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(params.PolicySets, []string{"second", "first", "second"}) ||
		params.PolicySetUIDs["second"] != "uid-second" || params.PolicySetUIDs["first"] != "uid-first" {
		t.Fatalf("projected declaration = %+v", params)
	}

	grant := v1alpha1.ServiceAccountGrantParameters{
		RoleSets:    []string{"read", "write", "read"},
		RoleSetUIDs: map[string]string{"read": "uid-read", "write": "uid-write"},
	}
	if err := grant.ProjectReferences(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(grant.RoleSets, []string{"read", "write", "read"}) ||
		grant.RoleSetUIDs["read"] != "uid-read" || grant.RoleSetUIDs["write"] != "uid-write" {
		t.Fatalf("name-only declaration changed during projection: %+v", grant)
	}
}

func TestCrossplaneProjectionRejectsConflicts(t *testing.T) {
	tests := []struct {
		name   string
		params v1alpha1.PolicyBindingParameters
	}{
		{
			name: "count mismatch",
			params: v1alpha1.PolicyBindingParameters{
				PolicySets: []string{"one", "two"}, PolicySetRefs: []policyapi.SetReference{{Name: "one", UID: "uid-one"}},
			},
		},
		{
			name: "name mismatch",
			params: v1alpha1.PolicyBindingParameters{
				PolicySets: []string{"one"}, PolicySetRefs: []policyapi.SetReference{{Name: "two", UID: "uid-two"}},
			},
		},
		{
			name: "duplicate name with conflicting UIDs",
			params: v1alpha1.PolicyBindingParameters{
				PolicySetRefs: []policyapi.SetReference{{Name: "one", UID: "uid-one"}, {Name: "one", UID: "uid-two"}},
			},
		},
		{
			name: "UID map disagrees",
			params: v1alpha1.PolicyBindingParameters{
				PolicySetUIDs: map[string]string{"one": "uid-other"}, PolicySetRefs: []policyapi.SetReference{{Name: "one", UID: "uid-one"}},
			},
		},
		{
			name: "UID map names an unreferenced set",
			params: v1alpha1.PolicyBindingParameters{
				PolicySetUIDs: map[string]string{"one": "uid-one"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.params.ProjectReferences(); err == nil {
				t.Fatal("conflicting declaration was accepted")
			}
		})
	}
}
