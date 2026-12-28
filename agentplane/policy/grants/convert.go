// Package grants converts policy sets during the transition to typed permissions.
package grants

import (
	"errors"
	"fmt"
	"strings"

	pb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
)

// Rule operations are the enum value names without operationPrefix, lowercased.
const operationPrefix = "OPERATION_"

func operations[T ~int32](names []string, values map[string]int32) ([]T, error) {
	var result []T
	seen := map[string]bool{}
	for _, name := range names {
		value := values[operationPrefix+strings.ToUpper(name)]
		if value == 0 || strings.ToLower(name) != name || seen[name] {
			return nil, fmt.Errorf("invalid or duplicate operation %q", name)
		}
		seen[name] = true
		result = append(result, T(value))
	}
	return result, nil
}

func names[T ~int32](ops []T, labels map[int32]string) []string {
	var result []string
	for _, op := range ops {
		result = append(result, strings.ToLower(strings.TrimPrefix(labels[int32(op)], operationPrefix)))
	}
	return result
}

func grant(r *pb.Rule) (*pb.Grant, error) {
	switch r.GetType() {
	case "storage_pool":
		return &pb.Grant{Permission: &pb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: &pb.ReadStoragePoolInventory{}}}, nil
	case "action_auto_approve":
		return &pb.Grant{Permission: &pb.Grant_AutoApprove{AutoApprove: r.Policy}}, nil
	case "session_inbox_access":
		return &pb.Grant{Permission: &pb.Grant_SendMessage{SendMessage: r.Targets}}, nil
	case "session_access":
		ops, err := operations[pb.SessionAccess_Operation](r.Operations, pb.SessionAccess_Operation_value)
		if err != nil {
			return nil, err
		}
		return &pb.Grant{Permission: &pb.Grant_Session{Session: &pb.SessionAccess{
			TargetIdentity: r.TargetIdentity, Operations: ops,
		}}}, nil
	case "environment":
		ops, err := operations[pb.EnvironmentAccess_Operation](r.Operations, pb.EnvironmentAccess_Operation_value)
		if err != nil {
			return nil, err
		}
		return &pb.Grant{Permission: &pb.Grant_Environment{Environment: &pb.EnvironmentAccess{
			Environments: r.Environments, Operations: ops,
		}}}, nil
	case "egress":
		return &pb.Grant{Permission: &pb.Grant_Http{Http: &pb.HttpAccess{
			Hosts: r.Hosts, Methods: r.Methods, Paths: r.Paths, ClusterInternal: r.ClusterInternal, CredentialRef: r.CredentialRef,
		}}}, nil
	case "gitSmartHttp":
		return &pb.Grant{Permission: &pb.Grant_Git{Git: &pb.GitAccess{CredentialRef: r.CredentialRef, Repository: r.GitSmartHttp}}}, nil
	case "githubApi":
		return &pb.Grant{Permission: &pb.Grant_Github{Github: &pb.GitHubAccess{CredentialRef: r.CredentialRef, Repository: r.GithubApi}}}, nil
	case "postgres":
		return &pb.Grant{Permission: &pb.Grant_Postgres{Postgres: &pb.PostgresAccess{CredentialRef: r.CredentialRef, Endpoint: r.Postgres}}}, nil
	default:
		return nil, fmt.Errorf("unsupported rule %q", r.GetType())
	}
}

func rule(g *pb.Grant) *pb.Rule {
	switch v := g.GetPermission().(type) {
	case *pb.Grant_ReadStoragePoolInventory:
		return &pb.Rule{Type: "storage_pool", Operations: []string{"read"}}
	case *pb.Grant_AutoApprove:
		return &pb.Rule{Type: "action_auto_approve", Policy: v.AutoApprove}
	case *pb.Grant_SendMessage:
		return &pb.Rule{Type: "session_inbox_access", Operations: []string{"send_message"}, Targets: v.SendMessage}
	case *pb.Grant_Session:
		return &pb.Rule{
			Type: "session_access", TargetIdentity: v.Session.GetTargetIdentity(),
			Operations: names(v.Session.GetOperations(), pb.SessionAccess_Operation_name),
		}
	case *pb.Grant_Environment:
		return &pb.Rule{
			Type: "environment", Environments: v.Environment.GetEnvironments(),
			Operations: names(v.Environment.GetOperations(), pb.EnvironmentAccess_Operation_name),
		}
	case *pb.Grant_Http:
		h := v.Http
		return &pb.Rule{
			Type: "egress", Hosts: h.GetHosts(), Methods: h.GetMethods(), Paths: h.GetPaths(),
			ClusterInternal: h.GetClusterInternal(), CredentialRef: h.GetCredentialRef(),
		}
	case *pb.Grant_Git:
		return &pb.Rule{Type: "gitSmartHttp", CredentialRef: v.Git.GetCredentialRef(), GitSmartHttp: v.Git.GetRepository()}
	case *pb.Grant_Github:
		return &pb.Rule{Type: "githubApi", CredentialRef: v.Github.GetCredentialRef(), GithubApi: v.Github.GetRepository()}
	case *pb.Grant_Postgres:
		return &pb.Rule{Type: "postgres", CredentialRef: v.Postgres.GetCredentialRef(), Postgres: v.Postgres.GetEndpoint()}
	default:
		return nil
	}
}

// Typed checks the inverse before dropping any fields. A selector unrecognized by
// this version must never become an unrestricted grant.
func Typed(spec *pb.PolicySetSpec) (*pb.PolicySetSpec, error) {
	if len(spec.GetGrants()) != 0 {
		if _, err := Legacy(spec); err != nil {
			return nil, err
		}
		return spec, nil
	}
	out := &pb.PolicySetSpec{}
	for i, r := range spec.GetRules() {
		g, err := grant(r)
		if err != nil {
			return nil, fmt.Errorf("rules[%d]: %w", i, err)
		}
		if !proto.Equal(r, rule(g)) {
			return nil, fmt.Errorf("rules[%d]: fields outside permission", i)
		}
		out.Grants = append(out.Grants, g)
	}
	return out, nil
}

// Legacy projects typed grants for readers of the previous API.
func Legacy(spec *pb.PolicySetSpec) (*pb.PolicySetSpec, error) {
	if len(spec.GetGrants()) == 0 {
		return spec, nil
	}
	if len(spec.GetRules()) != 0 {
		return nil, errors.New("mixed rules and grants")
	}
	out := &pb.PolicySetSpec{}
	for i, g := range spec.Grants {
		r := rule(g)
		back, err := grant(r)
		if err != nil || !proto.Equal(g, back) {
			return nil, fmt.Errorf("grants[%d]: unsupported permission or fields", i)
		}
		out.Rules = append(out.Rules, r)
	}
	return out, nil
}
