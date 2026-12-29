// Package policy reconciles declarative policy records through PolicyService.
package policy

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	ctrl "sigs.k8s.io/controller-runtime"
)

type PolicyService interface {
	GetIdentity(context.Context, *policypb.GetIdentityRequest, ...grpc.CallOption) (*policypb.GetIdentityResponse, error)
	GetPolicySet(context.Context, *policypb.GetPolicySetRequest, ...grpc.CallOption) (*policypb.GetPolicySetResponse, error)
	ResolvePolicySetReferences(context.Context, *policypb.ResolvePolicySetReferencesRequest, ...grpc.CallOption) (*policypb.ResolvePolicySetReferencesResponse, error)
	CreatePolicySet(context.Context, *policypb.CreatePolicySetRequest, ...grpc.CallOption) (*policypb.CreatePolicySetResponse, error)
	UpdatePolicySet(context.Context, *policypb.UpdatePolicySetRequest, ...grpc.CallOption) (*policypb.UpdatePolicySetResponse, error)
	DeletePolicySet(context.Context, *policypb.DeletePolicySetRequest, ...grpc.CallOption) (*policypb.DeletePolicySetResponse, error)
	GetPolicyBinding(context.Context, *policypb.GetPolicyBindingRequest, ...grpc.CallOption) (*policypb.GetPolicyBindingResponse, error)
	CreatePolicyBinding(context.Context, *policypb.CreatePolicyBindingRequest, ...grpc.CallOption) (*policypb.CreatePolicyBindingResponse, error)
	UpdatePolicyBinding(context.Context, *policypb.UpdatePolicyBindingRequest, ...grpc.CallOption) (*policypb.UpdatePolicyBindingResponse, error)
	DeletePolicyBinding(context.Context, *policypb.DeletePolicyBindingRequest, ...grpc.CallOption) (*policypb.DeletePolicyBindingResponse, error)
	GetEgressCredential(context.Context, *policypb.GetEgressCredentialRequest, ...grpc.CallOption) (*policypb.GetEgressCredentialResponse, error)
}

func keyOf(identity *policypb.PolicyResourceIdentity) records.Key {
	return records.Key{Name: identity.GetName(), UID: identity.GetUid()}
}

func requireReferenceIdentity(kind, name string, identity *policypb.PolicyResourceIdentity) (string, error) {
	if identity.GetName() != name || identity.GetUid() == "" {
		return "", fmt.Errorf("PolicyService returned an incomplete %s reference for %q", kind, name)
	}
	return identity.GetUid(), nil
}

func identityUID(service PolicyService) getReferenceUID {
	return func(ctx context.Context, name string) (string, error) {
		response, err := service.GetIdentity(ctx, &policypb.GetIdentityRequest{Name: name})
		if err != nil {
			return "", err
		}
		return requireReferenceIdentity("Identity", name, response.GetIdentity().GetIdentity())
	}
}

func policySetUID(service PolicyService) getReferenceUID {
	return func(ctx context.Context, name string) (string, error) {
		response, err := service.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: name})
		if err != nil {
			return "", err
		}
		return requireReferenceIdentity("PolicySet", name, response.GetPolicySet().GetIdentity())
	}
}

func policySetUIDs(ctx context.Context, service PolicyService, names []string) (map[string]string, error) {
	response, err := service.ResolvePolicySetReferences(ctx, &policypb.ResolvePolicySetReferencesRequest{Names: names})
	if status.Code(err) == codes.Unimplemented {
		// An older PolicyService may still be serving while the provider rolls out. Keep this
		// compatibility path limited to that version-skew signal; other errors fail closed.
		response = &policypb.ResolvePolicySetReferencesResponse{}
		for _, name := range names {
			legacy, legacyErr := service.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: name})
			if legacyErr != nil {
				return nil, legacyErr
			}
			response.PolicySetIdentities = append(response.PolicySetIdentities, legacy.GetPolicySet().GetIdentity())
		}
	} else if err != nil {
		return nil, err
	}
	identities := response.GetPolicySetIdentities()
	if len(identities) != len(names) {
		return nil, fmt.Errorf("PolicyService returned %d PolicySet references for %d names", len(identities), len(names))
	}
	resolved := make(map[string]string, len(names))
	for i, name := range names {
		uid, err := requireReferenceIdentity("PolicySet", name, identities[i])
		if err != nil {
			return nil, err
		}
		resolved[name] = uid
	}
	return resolved, nil
}

func egressCredentialUID(service PolicyService) getReferenceUID {
	return func(ctx context.Context, name string) (string, error) {
		response, err := service.GetEgressCredential(ctx, &policypb.GetEgressCredentialRequest{Name: name})
		if err != nil {
			return "", err
		}
		return requireReferenceIdentity("EgressCredential", name, response.GetRecord().GetIdentity())
	}
}

func policySetDesired(ctx context.Context, service PolicyService, cr *v1alpha1.PolicySet, previous *resourcepb.PolicySetSpec) (*resourcepb.PolicySetSpec, error) {
	if len(cr.Spec.ForProvider.Grants) == 0 {
		return nil, fmt.Errorf("specify at least one grant")
	}
	params := cr.Spec.ForProvider.DeepCopy()
	credentialNames, explicitUIDs, err := credentialReferences(params)
	if err != nil {
		return nil, err
	}
	spec, err := resourceproto.Encode(params, &resourcepb.PolicySetSpec{})
	if err != nil {
		return nil, err
	}
	// Compare the UID-only selectors that PolicyService stores.
	for _, grant := range spec.Grants {
		if policy := grant.GetAutoApprove(); policy != nil {
			if err := grants.CheckAction(policy); err != nil {
				return nil, err
			}
		}
		if target := grant.GetSession().GetTargetIdentity(); target != nil && !target.Self {
			if err := checkIdentityPin(ctx, service, target.Name, target.Uid); err != nil {
				return nil, err
			}
			target.Name = ""
		}
		for _, selector := range grant.GetEnvironment().GetEnvironments() {
			if b := selector.GetBoundIdentity(); b != nil && !b.Self {
				if err := checkIdentityPin(ctx, service, b.Name, b.Uid); err != nil {
					return nil, err
				}
				b.Name = ""
			}
			if target := selector.GetEnvironment(); target != nil {
				if target.Uid == "" {
					return nil, fmt.Errorf("Environment requires a UID")
				}
				target.Name = ""
			}
		}
	}
	configured := cr.Spec.ReferencePolicies
	var credentialPolicies map[string]v1alpha1.ReferencePolicy
	if configured != nil {
		credentialPolicies = configured.Credentials
	}
	// Status identifies stored pins across reordering. Never use a status UID
	// unless it is also in the service record.
	hints := make(map[string]string)
	previousUIDs := make(map[string]string)
	anonymous := make(map[string]bool)
	for _, rule := range previous.GetGrants() {
		ref := grants.Credential(rule)
		if ref == nil {
			continue
		}
		name := cr.Status.CredentialNames[ref.Uid]
		if name == "" {
			anonymous[ref.Uid] = true
			continue
		}
		hints[ref.Uid] = name
		if explicitUIDs[name] != "" || credentialPolicies[name].Resolve == v1alpha1.ReferenceResolveAlways {
			continue
		}
		if other, ok := previousUIDs[name]; ok && other != ref.Uid {
			return nil, fmt.Errorf("conflicting stored UIDs for credential %q; supply an explicit UID or use Always", name)
		}
		previousUIDs[name] = ref.Uid
	}
	lookup := egressCredentialUID(service)
	resolved, err := resolveNamedUIDs(ctx, credentialNames, previousUIDs, explicitUIDs, credentialPolicies, "credentials", lookup)
	if err != nil {
		return nil, err
	}
	for name, uid := range resolved {
		if explicitUIDs[name] != "" && hints[uid] != name {
			live, err := lookup(ctx, name)
			if err != nil {
				return nil, err
			}
			if live != uid {
				return nil, fmt.Errorf("credential %q no longer matches its UID", name)
			}
		}
		if len(anonymous) > 0 && !anonymous[uid] && previousUIDs[name] == "" && explicitUIDs[name] == "" && credentialPolicies[name].Resolve != v1alpha1.ReferenceResolveAlways {
			return nil, fmt.Errorf("cannot associate credential %q with a stored UID; supply an explicit UID or use Always", name)
		}
		hints[uid] = name
	}
	for i, rule := range spec.Grants {
		if ref := grants.Credential(rule); ref != nil {
			ref.Uid = resolved[grantCredential(&cr.Spec.ForProvider.Grants[i]).Name]
		}
	}
	cr.Status.CredentialNames = hints
	return spec, nil
}

func checkIdentityPin(ctx context.Context, service PolicyService, name, uid string) error {
	if uid == "" || uid == unresolvedUID {
		return fmt.Errorf("Identity target requires a pinned UID")
	}
	if name == "" {
		return nil
	}
	live, err := identityUID(service)(ctx, name)
	if err != nil {
		return err
	}
	if uid != live {
		return fmt.Errorf("Identity %q no longer matches its UID", name)
	}
	return nil
}

func grantCredential(g *v1alpha1.Grant) *v1alpha1.CredentialRef {
	switch {
	case g.HTTP != nil:
		return g.HTTP.CredentialRef
	case g.Git != nil:
		return &g.Git.CredentialRef
	case g.GitHub != nil:
		return &g.GitHub.CredentialRef
	case g.Postgres != nil:
		return &g.Postgres.CredentialRef
	}
	return nil
}

// Strip Crossplane-only names from the copy before encoding the service spec.
func credentialReferences(spec *v1alpha1.PolicySetParameters) ([]string, map[string]string, error) {
	names := make([]string, 0)
	uids := make(map[string]string)
	pinned := make(map[string]bool)
	for i := range spec.Grants {
		credential := grantCredential(&spec.Grants[i])
		if credential == nil {
			continue
		}
		name, uid := credential.Name, credential.UID
		if name == "" {
			return nil, nil, fmt.Errorf("missing credential name")
		}
		credential.Name = ""
		names = append(names, name)
		if uid != "" {
			if pinned[name] && uids[name] != uid {
				return nil, nil, fmt.Errorf("PolicySet names EgressCredential %q with inconsistent UIDs", name)
			}
			pinned[name] = true
			uids[name] = uid
		}
	}
	return names, uids, nil
}

// Status can identify a pin but cannot supply one. Only restore names for
// UIDs that are still present in the observed service record.
func resolveBindingSets(ctx context.Context, service PolicyService, refs []*resourcepb.SetReference, previous *resourcepb.PolicyBindingSpec, policies map[string]v1alpha1.ReferencePolicy, hints map[string]string) error {
	if len(refs) == 0 {
		return fmt.Errorf("specify at least one policySetRef")
	}
	if refs[0].Name == "" {
		if len(policies) != 0 {
			return fmt.Errorf("UID-only policySetRefs cannot be combined with named PolicySet settings")
		}
		for i, ref := range refs {
			uid, err := uuid.Parse(ref.Uid)
			if ref.Name != "" || err != nil || uid == uuid.Nil {
				return fmt.Errorf("policySetRefs[%d] must specify only a nonzero UID", i)
			}
			ref.Uid = uid.String()
		}
		return nil
	}
	// Resolve once per distinct name without changing reference order or multiplicity.
	pins := make(map[string]string)
	for _, ref := range refs {
		if ref.Name == "" {
			return fmt.Errorf("cannot mix named and UID-only policySetRefs")
		}
		if pin, ok := pins[ref.Name]; ok && pin != ref.Uid {
			return fmt.Errorf("conflicting UIDs for set %q", ref.Name)
		}
		pins[ref.Name] = ref.Uid
	}
	for name := range policies {
		if _, ok := pins[name]; !ok {
			return fmt.Errorf("referencePolicies.policySets[%q] does not name a referenced record", name)
		}
	}
	prior := map[string]string{}
	anonymous := map[string]bool{}
	verified := map[string]string{}
	for _, ref := range previous.GetPolicySetRefs() {
		name, uid := ref.GetName(), ref.GetUid()
		if name == "" {
			name = hints[uid]
			if name == "" {
				anonymous[uid] = true
				continue
			}
			verified[name] = uid
		}
		if policies[name].Resolve == v1alpha1.ReferenceResolveAlways {
			continue
		}
		if old, ok := prior[name]; ok && old != uid {
			return fmt.Errorf("stored set %q has conflicting UIDs", name)
		}
		prior[name] = uid
	}
	orderedNames := make([]string, 0, len(pins))
	seen := make(map[string]bool, len(pins))
	for _, ref := range refs {
		if !seen[ref.Name] {
			seen[ref.Name] = true
			orderedNames = append(orderedNames, ref.Name)
		}
	}
	lookupNames := make([]string, 0, len(orderedNames))
	for _, name := range orderedNames {
		uid := pins[name]
		always, err := resolvesAlways(policies[name])
		if err != nil {
			return err
		}
		if uid != "" && always {
			return fmt.Errorf("referencePolicies.policySets[%q] cannot use Always with an explicit UID", name)
		}
		if uid == "" && !always {
			old, known := prior[name]
			if known && old == "" || previous != nil && len(previous.PolicySetRefs) == 0 {
				return fmt.Errorf("missing stored pin for %q; supply an explicit UID or use Always", name)
			}
			uid = old
		}
		if uid == "" || verified[name] != uid {
			lookupNames = append(lookupNames, name)
		}
		pins[name] = uid
	}
	if len(lookupNames) != 0 {
		liveUIDs, err := policySetUIDs(ctx, service, lookupNames)
		if err != nil {
			return err
		}
		for _, name := range lookupNames {
			uid, live := pins[name], liveUIDs[name]
			always, _ := resolvesAlways(policies[name])
			if uid == "" && !always && len(anonymous) > 0 && !anonymous[live] {
				return fmt.Errorf("cannot associate %q with a stored UID; supply an explicit UID or use Always", name)
			}
			if uid != "" && live != uid {
				return fmt.Errorf("policySets reference %q no longer matches its pin", name)
			}
			pins[name] = live
		}
	}
	for _, name := range orderedNames {
		uid := pins[name]
		if uid == "" || uid == unresolvedUID {
			return fmt.Errorf("missing policySets UID for %q", name)
		}
	}
	for _, ref := range refs {
		ref.Uid = pins[ref.Name]
	}
	return nil
}

func bindingDesired(ctx context.Context, service PolicyService, cr *v1alpha1.PolicyBinding, previous *resourcepb.PolicyBindingSpec) (*resourcepb.PolicyBindingSpec, error) {
	spec, err := resourceproto.Encode(cr.Spec.ForProvider, &resourcepb.PolicyBindingSpec{})
	if err != nil {
		return nil, err
	}
	configured := cr.Spec.ReferencePolicies
	var setPolicies map[string]v1alpha1.ReferencePolicy
	var identityPolicy v1alpha1.ReferencePolicy
	if configured != nil {
		setPolicies = configured.PolicySets
		if configured.Identity != nil {
			identityPolicy = *configured.Identity
		}
	}
	err = resolveBindingSets(ctx, service, spec.PolicySetRefs, previous, setPolicies, cr.Status.PolicySetNames)
	if err != nil {
		return nil, err
	}
	pins := setHints(previous.GetPolicySetRefs(), spec.PolicySetRefs, cr.Status.PolicySetNames)
	for _, ref := range spec.PolicySetRefs {
		ref.Name = ""
	}
	identity := spec.GetSubject().GetIdentity()
	if identity == nil {
		if !spec.GetSubject().GetAllIdentities() {
			return nil, fmt.Errorf("subject requires an Identity or allIdentities: true")
		}
		if configured != nil && configured.Identity != nil {
			return nil, fmt.Errorf("referencePolicies.identity requires forProvider.subject.identity")
		}
		cr.Status.PolicySetNames = pins
		cr.Status.IdentityNames = nil
		return spec, nil
	}
	previousIdentity := previous.GetSubject().GetIdentity()
	always, err := resolvesAlways(identityPolicy)
	if err != nil {
		return nil, err
	}
	name, uid := identity.GetName(), identity.GetUid()
	if always && uid != "" {
		return nil, fmt.Errorf("referencePolicies.identity cannot use Always with an explicit UID")
	}
	if name != "" {
		old := previousIdentity.GetUid()
		hint := cr.Status.IdentityNames[old]
		priorName := previousIdentity.GetName()
		if priorName == "" {
			priorName = hint
		}
		if !always && uid == "" && previousIdentity != nil && (priorName == name || priorName == "") {
			if old == "" {
				return nil, fmt.Errorf("stored Identity lacks a UID")
			}
			uid = old
		}
		if always || uid == "" || old != uid || hint != name || previousIdentity.GetName() != "" {
			live, err := identityUID(service)(ctx, name)
			if err != nil {
				return nil, fmt.Errorf("resolve Identity %q: %w", name, err)
			}
			if uid != "" && live != uid {
				return nil, fmt.Errorf("Identity %q no longer matches its pin", name)
			}
			uid = live
		}
	}
	if name == "" {
		pin, err := uuid.Parse(uid)
		if err != nil || pin == uuid.Nil {
			return nil, fmt.Errorf("subject.identity.uid must be a nonzero UUID")
		}
		uid = pin.String()
	}
	if uid == "" || uid == unresolvedUID {
		return nil, fmt.Errorf("subject.identity requires a nonzero UID")
	}
	cr.Status.PolicySetNames = pins
	old := previousIdentity.GetUid()
	hint := cr.Status.IdentityNames[old]
	cr.Status.IdentityNames = nil
	if name != "" {
		cr.Status.IdentityNames = map[string]string{uid: name}
		if hint != "" && old != uid {
			cr.Status.IdentityNames[old] = hint
		}
	}
	identity.Name, identity.Uid = "", uid
	return spec, nil
}

func sets(service PolicyService) records.Operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec] {
	return records.Operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec]{
		Kind:                    v1alpha1.PolicySetGroupVersionKind,
		ResolvePreviousOnUpdate: true,
		Desired: func(ctx context.Context, cr *v1alpha1.PolicySet, previous *resourcepb.PolicySetSpec) (*resourcepb.PolicySetSpec, error) {
			return policySetDesired(ctx, service, cr, previous)
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*resourcepb.PolicySetSpec], error) {
			response, err := service.GetPolicySet(ctx, &policypb.GetPolicySetRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetPolicySet()
			if err != nil {
				return records.Record[*resourcepb.PolicySetSpec]{}, err
			}
			spec := got.GetSpec()
			return records.Record[*resourcepb.PolicySetSpec]{Key: keyOf(got.GetIdentity()), Spec: spec}, err
		},
		Create: func(ctx context.Context, name, key string, spec *resourcepb.PolicySetSpec) error {
			_, err := service.CreatePolicySet(ctx, &policypb.CreatePolicySetRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, uid string, spec *resourcepb.PolicySetSpec) error {
			_, err := service.UpdatePolicySet(ctx, &policypb.UpdatePolicySetRequest{RecordUid: uid, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, uid string) error {
			_, err := service.DeletePolicySet(ctx, &policypb.DeletePolicySetRequest{RecordUid: uid})
			return err
		},
	}
}

func bindings(service PolicyService) records.Operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec] {
	return records.Operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec]{
		Kind:                    v1alpha1.PolicyBindingGroupVersionKind,
		ResolvePreviousOnUpdate: true,
		Desired: func(ctx context.Context, cr *v1alpha1.PolicyBinding, previous *resourcepb.PolicyBindingSpec) (*resourcepb.PolicyBindingSpec, error) {
			return bindingDesired(ctx, service, cr, previous)
		},
		Get: func(ctx context.Context, name, createKey string) (records.Record[*resourcepb.PolicyBindingSpec], error) {
			response, err := service.GetPolicyBinding(ctx, &policypb.GetPolicyBindingRequest{Name: name, CreateIdempotencyKey: createKey})
			got := response.GetBinding()
			return records.Record[*resourcepb.PolicyBindingSpec]{Key: keyOf(got.GetIdentity()), Spec: got.GetSpec()}, err
		},
		Create: func(ctx context.Context, name, key string, spec *resourcepb.PolicyBindingSpec) error {
			_, err := service.CreatePolicyBinding(ctx, &policypb.CreatePolicyBindingRequest{Name: name, IdempotencyKey: key, Spec: spec})
			return err
		},
		Update: func(ctx context.Context, uid string, spec *resourcepb.PolicyBindingSpec) error {
			_, err := service.UpdatePolicyBinding(ctx, &policypb.UpdatePolicyBindingRequest{RecordUid: uid, Spec: spec})
			return err
		},
		Delete: func(ctx context.Context, uid string) error {
			_, err := service.DeletePolicyBinding(ctx, &policypb.DeletePolicyBindingRequest{RecordUid: uid})
			return err
		},
	}
}

func Setup(mgr ctrl.Manager, service policypb.PolicyServiceClient) error {
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-policy-binding").For(&v1alpha1.PolicyBinding{}).
		Complete(records.NewReconciler(mgr, bindings(service))); err != nil {
		return err
	}
	if err := ctrl.NewControllerManagedBy(mgr).Named("agentplane-policy-set").For(&v1alpha1.PolicySet{}).
		Complete(records.NewReconciler(mgr, sets(service))); err != nil {
		return err
	}
	return ctrl.NewControllerManagedBy(mgr).Named("agentplane-egress-credential").For(&v1alpha1.EgressCredential{}).Complete(records.NewReconciler(mgr, egressCredentialOperations(service)))
}

func setHints(previous, desired []*resourcepb.SetReference, hints map[string]string) map[string]string {
	pins := make(map[string]string)
	// Observe and Update both compute desired state. Keep hints for the
	// observed pins until PolicyService confirms their replacements.
	for _, ref := range previous {
		if name := hints[ref.GetUid()]; name != "" {
			pins[ref.GetUid()] = name
		}
	}
	for _, ref := range desired {
		if ref.Name != "" {
			pins[ref.Uid] = ref.Name
		}
	}
	return pins
}
