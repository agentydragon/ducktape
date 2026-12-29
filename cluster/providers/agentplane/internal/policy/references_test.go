package policy

import (
	"context"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type referenceService struct {
	policypb.PolicyServiceClient
	identities  map[string]string
	policySets  map[string]string
	credentials map[string]string
	lookupErr   map[string]error
	lookups     map[string]int
	batchCalls  int
	batchNames  [][]string
	batchErr    error
	batchReply  *policypb.ResolvePolicySetReferencesResponse
	getSetCalls int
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
	f.getSetCalls++
	uid, err := f.lookup("policySet", in.GetName(), f.policySets)
	if err != nil {
		return nil, err
	}
	return &policypb.GetPolicySetResponse{PolicySet: &policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: in.GetName(), Uid: uid},
	}}, nil
}

func (f *referenceService) ResolvePolicySetReferences(_ context.Context, in *policypb.ResolvePolicySetReferencesRequest, _ ...grpc.CallOption) (*policypb.ResolvePolicySetReferencesResponse, error) {
	f.batchCalls++
	f.batchNames = append(f.batchNames, append([]string(nil), in.GetNames()...))
	if f.batchErr != nil {
		return nil, f.batchErr
	}
	if f.batchReply != nil {
		return f.batchReply, nil
	}
	response := &policypb.ResolvePolicySetReferencesResponse{}
	for _, name := range in.GetNames() {
		uid, err := f.lookup("policySet", name, f.policySets)
		if err != nil {
			return nil, err
		}
		response.PolicySetIdentities = append(response.PolicySetIdentities, &policypb.PolicyResourceIdentity{Name: name, Uid: uid})
	}
	return response, nil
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
		Subject: v1alpha1.Subject{Identity: &v1alpha1.IdentityRef{Name: "agent"}}, PolicySetRefs: []v1alpha1.SetReference{{Name: "access"}},
	}}}
	got, err := bindingDesired(ctx, service, cr, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: "identity-1"}}},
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
	if service.batchCalls != 1 || service.getSetCalls != 0 {
		t.Fatalf("initial named PolicySet resolution used %d batched and %d legacy calls", service.batchCalls, service.getSetCalls)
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
	if service.batchCalls != 2 || service.getSetCalls != 0 {
		t.Fatalf("Always replacement resolution used %d batched and %d legacy calls", service.batchCalls, service.getSetCalls)
	}
}

func TestBindingAlwaysMigratesAndReconcilesByUID(t *testing.T) {
	ctx := context.Background()
	service := &referenceService{identities: map[string]string{"agent": "i"}, policySets: map[string]string{"one": "a", "two": "b"}}
	always := v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways}
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{
		ForProvider:       v1alpha1.PolicyBindingParameters{Subject: v1alpha1.Subject{Identity: &v1alpha1.IdentityRef{Name: "agent"}}, PolicySetRefs: []v1alpha1.SetReference{{Name: "two"}, {Name: "one"}, {Name: "two"}}},
		ReferencePolicies: &v1alpha1.PolicyBindingReferencePolicies{Identity: &always, PolicySets: map[string]v1alpha1.ReferencePolicy{"one": always, "two": always}},
	}}
	previous := &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: "agent", Uid: "old"}}}, PolicySetRefs: []*resourcepb.SetReference{{Name: "one", Uid: "a"}, {Name: "two", Uid: "b"}}}
	want := &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: "i"}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: "b"}, {Uid: "a"}, {Uid: "b"}}}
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
	if err != nil || got.Subject.GetIdentity().Uid != "i" {
		t.Fatalf("switch to IfNotPresent lost the observed Identity: %v, %v", got, err)
	}
	cr.Status.IdentityNames = nil
	if _, err := bindingDesired(ctx, service, cr, want); err == nil {
		t.Fatal("switch to IfNotPresent adopted a replacement Identity")
	}
}

func TestBindingExplicitUIDsNeedNoNames(t *testing.T) {
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject:       v1alpha1.Subject{Identity: &v1alpha1.IdentityRef{UID: "CCCCCCCC-1111-2222-3333-000000000000"}},
		PolicySetRefs: []v1alpha1.SetReference{{UID: "CCCCCCCC-1111-2222-3333-000000000002"}, {UID: "CCCCCCCC-1111-2222-3333-000000000001"}},
	}}}
	service := &referenceService{}
	got, err := bindingDesired(context.Background(), service, cr, nil)
	want := &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: "cccccccc-1111-2222-3333-000000000000"}}}, PolicySetRefs: []*resourcepb.SetReference{{Uid: "cccccccc-1111-2222-3333-000000000002"}, {Uid: "cccccccc-1111-2222-3333-000000000001"}}}
	if err != nil || !proto.Equal(got, want) || len(service.lookups) != 0 {
		t.Fatalf("direct refs: %v, %v, %v", got, err, service.lookups)
	}
	again, err := bindingDesired(t.Context(), service, cr, want)
	if err != nil || !proto.Equal(again, want) {
		t.Fatalf("observe drift: %v, %v", again, err)
	}
	cr.Spec.ForProvider.PolicySetRefs = []v1alpha1.SetReference{{Name: "other"}}
	if _, err := bindingDesired(context.Background(), service, cr, want); err == nil {
		t.Fatal("accepted contradictory declarations")
	}
}

func TestBindingDesiredHonorsExplicitPinsAndRejectsMissingTargets(t *testing.T) {
	ctx := context.Background()
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject:       v1alpha1.Subject{Identity: &v1alpha1.IdentityRef{Name: "agent", UID: "identity-explicit"}},
		PolicySetRefs: []v1alpha1.SetReference{{Name: "access", UID: "set-explicit"}},
	}}}
	previous := &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Name: "agent", Uid: "identity-old"}}},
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
		Subject: v1alpha1.Subject{Identity: &v1alpha1.IdentityRef{Name: "not-created"}}, PolicySetRefs: []v1alpha1.SetReference{{Name: "also-not-created"}},
	}}}
	if _, err := bindingDesired(ctx, &referenceService{}, missing, nil); status.Code(err) != codes.NotFound {
		t.Fatalf("missing new reference error = %v, want NotFound for retry", err)
	}
}

func TestBindingDesiredPreservesDuplicateSetNames(t *testing.T) {
	service := &referenceService{policySets: map[string]string{"access": "set-access", "write": "set-write"}}
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject:       v1alpha1.Subject{AllIdentities: true},
		PolicySetRefs: []v1alpha1.SetReference{{Name: "access"}, {Name: "write"}, {Name: "access"}},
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
	if service.batchCalls != 1 || service.getSetCalls != 0 || len(service.batchNames) != 1 || !slices.Equal(service.batchNames[0], []string{"access", "write"}) {
		t.Fatalf("named PolicySet resolutions = %v batched calls and %d legacy calls, want one ordered batch", service.batchNames, service.getSetCalls)
	}
}

func TestBindingPolicySetResolutionSupportsDeploymentSequencing(t *testing.T) {
	ctx := context.Background()
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject:       v1alpha1.Subject{AllIdentities: true},
		PolicySetRefs: []v1alpha1.SetReference{{Name: "one"}, {Name: "two"}},
	}}}
	service := &referenceService{
		policySets: map[string]string{"one": "set-one", "two": "set-two"},
		batchErr:   status.Error(codes.Unimplemented, "older PolicyService"),
	}
	got, err := bindingDesired(ctx, service, cr, nil)
	if err != nil || got.GetPolicySetRefs()[0].GetUid() != "set-one" || got.GetPolicySetRefs()[1].GetUid() != "set-two" {
		t.Fatalf("legacy PolicyService rollout resolution = %v, %v", got, err)
	}
	if service.batchCalls != 1 || service.getSetCalls != 2 {
		t.Fatalf("version-skew resolution used %d batch and %d legacy calls, want one batch probe and two fallback lookups", service.batchCalls, service.getSetCalls)
	}

	service = &referenceService{
		policySets: map[string]string{"one": "set-one", "two": "set-two"},
		batchErr:   status.Error(codes.Unavailable, "temporarily unavailable"),
	}
	if _, err := bindingDesired(ctx, service, cr, nil); status.Code(err) != codes.Unavailable {
		t.Fatalf("unavailable batch resolution error = %v, want Unavailable", err)
	}
	if service.batchCalls != 1 || service.getSetCalls != 0 {
		t.Fatalf("non-version-skew error used %d batch and %d legacy calls", service.batchCalls, service.getSetCalls)
	}
}

func TestBindingPolicySetResolutionRejectsMisorderedBatchResponse(t *testing.T) {
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject:       v1alpha1.Subject{AllIdentities: true},
		PolicySetRefs: []v1alpha1.SetReference{{Name: "one"}, {Name: "two"}},
	}}}
	service := &referenceService{batchReply: &policypb.ResolvePolicySetReferencesResponse{PolicySetIdentities: []*policypb.PolicyResourceIdentity{
		{Name: "two", Uid: "set-two"},
		{Name: "one", Uid: "set-one"},
	}}}
	if _, err := bindingDesired(context.Background(), service, cr, nil); err == nil {
		t.Fatal("accepted a PolicyService response out of request order")
	}
	if service.batchCalls != 1 || service.getSetCalls != 0 {
		t.Fatalf("malformed batch response used %d batch and %d legacy calls, want fail-closed batch handling", service.batchCalls, service.getSetCalls)
	}
}

func TestBindingDoesNotLookUpAmbiguousStoredReferences(t *testing.T) {
	ctx := context.Background()
	cr := &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{ForProvider: v1alpha1.PolicyBindingParameters{
		Subject: v1alpha1.Subject{AllIdentities: true}, PolicySetRefs: []v1alpha1.SetReference{{Name: "access"}},
	}}}
	service := &referenceService{policySets: map[string]string{"access": "replacement"}}
	for _, refs := range [][]*resourcepb.SetReference{
		nil,
		{{Name: "access"}},
		{{Name: "access", Uid: "first"}, {Name: "access", Uid: "second"}},
	} {
		previous := &resourcepb.PolicyBindingSpec{PolicySetRefs: refs}
		if _, err := bindingDesired(ctx, service, cr, previous); err == nil || len(service.lookups) != 0 {
			t.Fatalf("stored refs %v led to error %v and lookups %v, want refusal without lookup", refs, err, service.lookups)
		}
	}
	cr.Spec.ForProvider.PolicySetRefs = []v1alpha1.SetReference{{Name: "access", UID: "explicit"}}
	service.policySets["access"] = "explicit"
	got, err := bindingDesired(ctx, service, cr, &resourcepb.PolicyBindingSpec{})
	if err != nil || got.GetPolicySetRefs()[0].GetUid() != "explicit" {
		t.Fatalf("explicit repair = %v, %v", got, err)
	}
}

func TestPolicySetDesiredResolvesCredentialReferences(t *testing.T) {
	ctx := context.Background()
	cr := &v1alpha1.PolicySet{Spec: v1alpha1.PolicySetSpec{ForProvider: v1alpha1.PolicySetParameters{Grants: []v1alpha1.Grant{{
		HTTP: &v1alpha1.HTTPAccess{Hosts: []string{"api.example.test"}, CredentialRef: &v1alpha1.CredentialRef{Name: "api-token"}},
	}}}}}
	service := &referenceService{credentials: map[string]string{"api-token": "credential-1"}}
	got, err := policySetDesired(ctx, service, cr, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"api.example.test"}, CredentialRef: &resourcepb.CredentialRef{Uid: "credential-1"}}}}}}
	if !proto.Equal(got, want) {
		t.Fatalf("resolved PolicySet = %v, want %v", got, want)
	}

	service.credentials["api-token"] = "credential-explicit"
	observed, err := policySetDesired(ctx, service, cr, want)
	if err != nil || !proto.Equal(observed, want) {
		t.Fatalf("IfNotPresent changed the original pin: %v, %v", observed, err)
	}
	cr.Status.CredentialNames = nil
	if _, err := policySetDesired(ctx, service, cr, want); err == nil {
		t.Fatal("lost status allowed a replacement to be adopted")
	}
	cr.Spec.ReferencePolicies = &v1alpha1.PolicySetReferencePolicies{Credentials: map[string]v1alpha1.ReferencePolicy{"api-token": {Resolve: v1alpha1.ReferenceResolveAlways}}}
	refreshed, err := policySetDesired(ctx, service, cr, want)
	if err != nil || refreshed.GetGrants()[0].GetHttp().GetCredentialRef().GetUid() != "credential-explicit" {
		t.Fatalf("Always did not refresh a lost pin: %v, %v", refreshed, err)
	}
	cr.Spec.ReferencePolicies = nil
	cr.Spec.ForProvider.Grants[0].HTTP.CredentialRef.UID = "credential-explicit"
	got, err = policySetDesired(ctx, service, cr, want)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetGrants()[0].GetHttp().GetCredentialRef().GetUid() != "credential-explicit" {
		t.Fatalf("explicit credential UID did not replace stored pin: %v", got)
	}
	cr.Spec.ReferencePolicies = &v1alpha1.PolicySetReferencePolicies{
		Credentials: map[string]v1alpha1.ReferencePolicy{"api-token": {Resolve: v1alpha1.ReferenceResolveAlways}},
	}
	if _, err := policySetDesired(ctx, service, cr, want); err == nil {
		t.Fatal("explicit credential UID with Always unexpectedly resolved")
	}
}

func TestPolicySetPinsSurviveObservation(t *testing.T) {
	service := &referenceService{identities: map[string]string{"worker": "original"}}
	cr := &v1alpha1.PolicySet{}
	bound := &v1alpha1.BoundIdentitySelector{Name: "worker", UID: "original"}
	cr.Spec.ForProvider.Grants = []v1alpha1.Grant{
		{Session: &v1alpha1.SessionAccess{Operations: []string{"OPERATION_READ"}, TargetIdentity: v1alpha1.SessionIdentity{Name: "worker", UID: "original"}}},
		{Environment: &v1alpha1.EnvironmentAccess{Operations: []string{"OPERATION_RESUME"}, Environments: []v1alpha1.EnvironmentSelector{{Environment: &v1alpha1.EnvironmentTarget{Name: "environment", UID: "target"}, BoundIdentity: bound}}}},
	}
	stored, err := policySetDesired(t.Context(), service, cr, nil)
	if err != nil {
		t.Fatal(err)
	}
	session := stored.Grants[0].GetSession().TargetIdentity
	selector := stored.Grants[1].GetEnvironment().Environments[0]
	if session.Name != "" || session.Uid != "original" || selector.Environment.Name != "" || selector.Environment.Uid != "target" || selector.BoundIdentity.Name != "" || selector.BoundIdentity.Uid != "original" {
		t.Fatalf("expected UID-only selectors, got %v", stored)
	}
	observed, err := policySetDesired(t.Context(), service, cr, stored)
	if err != nil || !proto.Equal(observed, stored) {
		t.Fatalf("drift: %v, %v", observed, err)
	}
	service.identities["worker"] = "replacement"
	if _, err := policySetDesired(t.Context(), service, cr, stored); err == nil {
		t.Fatal("accepted replacement")
	}
	cr.Spec.ForProvider.Grants = cr.Spec.ForProvider.Grants[1:]
	bound.UID = ""
	if _, err := policySetDesired(t.Context(), service, cr, stored); err == nil {
		t.Fatal("accepted unpinned bound identity")
	}
}

func TestPolicySetPassesSelfSessionTarget(t *testing.T) {
	cr := &v1alpha1.PolicySet{}
	cr.Spec.ForProvider.Grants = []v1alpha1.Grant{
		{Session: &v1alpha1.SessionAccess{Operations: []string{"OPERATION_CREATE"}, TargetIdentity: v1alpha1.SessionIdentity{Self: true}}},
	}
	stored, err := policySetDesired(t.Context(), &referenceService{}, cr, nil)
	if err != nil || !proto.Equal(stored.Grants[0].GetSession().GetTargetIdentity(), &resourcepb.SessionIdentity{Self: true}) {
		t.Fatalf("self Session target = %v, %v; want it stored as self", stored, err)
	}
}

func TestConflictingBindingPins(t *testing.T) {
	refs := []*resourcepb.SetReference{{Name: "one", Uid: "original"}, {Name: "one", Uid: "replacement"}}
	service := &referenceService{}
	if err := resolveBindingSets(t.Context(), service, refs, nil, nil, nil); err == nil || len(service.lookups) != 0 {
		t.Fatal("expected conflicting pins to fail before lookup")
	}
}
