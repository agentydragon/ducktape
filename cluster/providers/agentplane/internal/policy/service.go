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
	"google.golang.org/grpc"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
)

type PolicyService interface {
	GetIdentity(context.Context, *policypb.GetIdentityRequest, ...grpc.CallOption) (*policypb.GetIdentityResponse, error)
	GetPolicySet(context.Context, *policypb.GetPolicySetRequest, ...grpc.CallOption) (*policypb.GetPolicySetResponse, error)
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
	spec, err := resourceproto.Encode(cr.Spec.ForProvider, &resourcepb.PolicySetSpec{})
	if err != nil {
		return nil, err
	}
	// Compare the UID-only selectors that PolicyService stores.
	for _, grant := range spec.Grants {
		if target := grant.GetSession().GetTargetIdentity(); target != nil {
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
			if sandbox := selector.GetSandbox(); sandbox != nil {
				if sandbox.Uid == "" {
					return nil, fmt.Errorf("sandbox requires a UID")
				}
				sandbox.Name = ""
			}
		}
	}
	configured := cr.Spec.ReferencePolicies
	var credentialPolicies map[string]v1alpha1.ReferencePolicy
	if configured != nil {
		credentialPolicies = configured.Credentials
	}
	credentialNames, explicitUIDs, err := credentialReferences(spec)
	if err != nil {
		return nil, err
	}
	_, previousUIDs, err := credentialReferences(previous)
	if err != nil {
		return nil, fmt.Errorf("read stored credential references: %w", err)
	}
	resolved, err := resolveNamedUIDs(
		ctx, credentialNames, previousUIDs, explicitUIDs, credentialPolicies, "credentials", egressCredentialUID(service),
	)
	if err != nil {
		return nil, err
	}
	for _, rule := range spec.GetGrants() {
		if credential := grants.Credential(rule); credential != nil {
			credential.Uid = resolved[credential.GetName()]
		}
	}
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

func credentialReferences(spec *resourcepb.PolicySetSpec) ([]string, map[string]string, error) {
	names := make([]string, 0)
	uids := make(map[string]string)
	pinned := make(map[string]bool)
	for _, rule := range spec.GetGrants() {
		credential := grants.Credential(rule)
		if credential == nil {
			continue
		}
		name, uid := credential.GetName(), credential.GetUid()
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
func bindingSets(ctx context.Context, service PolicyService, desired v1alpha1.PolicyBindingParameters, previous *resourcepb.PolicyBindingSpec, policies map[string]v1alpha1.ReferencePolicy, hints map[string]string) ([]*resourcepb.SetReference, error) {
	for _, ref := range desired.PolicySetRefs {
		if ref.Name != "" {
			continue
		}
		if len(policies) != 0 {
			return nil, fmt.Errorf("UID-only policySetRefs cannot be combined with named PolicySet settings")
		}
		refs := make([]*resourcepb.SetReference, len(desired.PolicySetRefs))
		for i, pin := range desired.PolicySetRefs {
			if pin.Name != "" || pin.UID == "" || pin.UID == unresolvedUID {
				return nil, fmt.Errorf("policySetRefs[%d] must specify only a nonzero UID", i)
			}
			refs[i] = &resourcepb.SetReference{Uid: pin.UID}
		}
		return refs, nil
	}
	names := make([]string, 0, len(desired.PolicySetRefs))
	explicit := make(map[string]string)
	for _, ref := range desired.PolicySetRefs {
		if uid, ok := explicit[ref.Name]; ok && uid != ref.UID {
			return nil, fmt.Errorf("conflicting UIDs for set %q", ref.Name)
		}
		names = append(names, ref.Name)
		explicit[ref.Name] = ref.UID
	}
	return verifiedSetReferences(ctx, names, explicit, previous != nil, previous.GetPolicySetRefs(), policies, hints, "policySets", policySetUID(service))
}

func verifiedSetReferences(ctx context.Context, names []string, explicit map[string]string, existing bool, previous []*resourcepb.SetReference, policies map[string]v1alpha1.ReferencePolicy, hints map[string]string, field string, lookup getReferenceUID) ([]*resourcepb.SetReference, error) {
	var named []*resourcepb.SetReference
	anonymous := map[string]bool{}
	verified := map[string]string{}
	for _, ref := range previous {
		name, uid := ref.GetName(), ref.GetUid()
		if name == "" {
			name = hints[uid]
			if name == "" {
				anonymous[uid] = true
				continue
			}
			verified[name] = uid
		}
		if policies[name].Resolve != v1alpha1.ReferenceResolveAlways {
			named = append(named, &resourcepb.SetReference{Name: name, Uid: uid})
		}
	}
	get := func(ctx context.Context, name string) (string, error) {
		uid, err := lookup(ctx, name)
		if err == nil && len(anonymous) > 0 && policies[name].Resolve != v1alpha1.ReferenceResolveAlways && !anonymous[uid] {
			return "", fmt.Errorf("cannot associate %q with a stored UID; supply an explicit UID or use Always", name)
		}
		if err == nil {
			verified[name] = uid
		}
		return uid, err
	}
	refs, err := resolveSetReferences(ctx, names, explicit, existing && len(previous) == 0, named, policies, field, get)
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		if ref.Uid == "" || ref.Uid == unresolvedUID {
			return nil, fmt.Errorf("missing %s UID for %q", field, ref.Name)
		}
		if verified[ref.Name] != ref.Uid {
			uid, err := lookup(ctx, ref.Name)
			if err != nil {
				return nil, err
			}
			if uid != ref.Uid {
				return nil, fmt.Errorf("%s reference %q no longer matches its pin", field, ref.Name)
			}
			verified[ref.Name] = uid
		}
	}
	return refs, nil
}

func bindingDesired(ctx context.Context, service PolicyService, cr *v1alpha1.PolicyBinding, previous *resourcepb.PolicyBindingSpec) (*resourcepb.PolicyBindingSpec, error) {
	desired := cr.Spec.ForProvider
	spec, err := resourceproto.Encode(struct {
		Subject   v1alpha1.Subject `json:"subject"`
		ExpiresAt *metav1.Time     `json:"expiresAt,omitempty"`
	}{Subject: desired.Subject, ExpiresAt: desired.ExpiresAt}, &resourcepb.PolicyBindingSpec{})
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
	spec.PolicySetRefs, err = bindingSets(ctx, service, desired, previous, setPolicies, cr.Status.PolicySetNames)
	if err != nil {
		return nil, err
	}
	pins := setHints(previous.GetPolicySetRefs(), spec.PolicySetRefs, cr.Status.PolicySetNames)
	for _, ref := range spec.PolicySetRefs {
		ref.Name = ""
	}
	identity := spec.GetSubject().GetIdentity()
	if identity == nil {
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
