package policycontroller

import (
	"context"
	"errors"
	"fmt"
	"slices"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
)

const RoleSetUnavailable = "RoleSetUnavailable"

func (r *Reconciler) expandGrant(ctx context.Context, grant *policyapi.ServiceAccountGrant) (expansion, error) {
	spec := grant.Spec
	account, e, err := r.subject(ctx, spec.ServiceAccount.Namespace, spec.ServiceAccount.Name, r.grantNamespaces())
	if account == nil {
		return e, err
	}
	var natives []native
	missing := unavailableSets{reason: RoleSetUnavailable, kind: "KubernetesRoleSets"}
	if len(spec.RoleSetRefs) == 0 {
		return expansion{reason: RoleSetUnavailable, message: "missing RoleSet references"}, nil
	}
	for _, ref := range spec.RoleSetRefs {
		name := ref.Name
		if name == "" {
			name = ref.UID
		}
		var set policyapi.KubernetesRoleSet
		record, err := r.Policies.ReferencedSet(ctx, identitystore.RoleSet, ref.UID)
		if err == nil {
			err = record.Decode(&set)
		}
		if errors.Is(err, identitystore.ErrPolicyNotFound) || (err == nil && set.DeletionTimestamp != nil) {
			missing.names = append(missing.names, name)
			continue
		}
		if err != nil {
			return expansion{}, err
		}
		if (ref.Name != "" && record.Name != ref.Name) || !policyapi.MatchesUID(ref.UID, record.UID.String()) {
			missing.names = append(missing.names, name)
			continue
		}
		for _, rule := range set.Spec.Rules {
			scoped, err := roleSetScopes(rule)
			if err != nil {
				return expansion{}, fmt.Errorf("KubernetesRoleSet %s: %w", name, err)
			}
			natives = append(natives, scoped...)
		}
	}
	return r.expandNatives(ctx, grantOwner, grant, account, natives, missing)
}

func (r *Reconciler) grantNamespaces() []string {
	if slices.Contains(r.SubjectNamespaces, r.AccountsNamespace) {
		return r.SubjectNamespaces
	}
	return append(slices.Clone(r.SubjectNamespaces), r.AccountsNamespace)
}

func roleSetScopes(rule policyapi.KubernetesRule) ([]native, error) {
	switch rule.Type {
	case "role_binding":
		var out []native
		for _, ns := range rule.Namespaces {
			out = append(out, native{Namespace: ns, Role: *rule.Role})
		}
		return out, nil
	case "cluster_role_binding":
		return []native{{Role: policyapi.RoleRef{Kind: "ClusterRole", Name: rule.ClusterRole}}}, nil
	}
	return nil, fmt.Errorf("unknown rule type %q", rule.Type)
}
