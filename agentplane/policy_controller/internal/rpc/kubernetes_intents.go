package rpc

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

type intentObject[T any] interface {
	*T
	policyObject
	SetDeletionTimestamp(*metav1.Time)
}

func newKubernetesIntent[T, Spec any, O intentObject[T]](s *Service, name string, wire proto.Message, spec func(O) *Spec) (O, error) {
	if err := checkedPolicyName(name); err != nil {
		return nil, err
	}
	if !wire.ProtoReflect().IsValid() {
		return nil, status.Error(codes.InvalidArgument, "spec is required")
	}
	out := O(new(T))
	out.SetName(name)
	out.SetNamespace(s.namespace)
	out.SetUID(newPolicyMeta(s.namespace, name).UID)
	out.SetCreationTimestamp(metav1.Now())
	out.SetGeneration(1)
	desired := spec(out)
	if err := decodeSpec(wire, desired); err != nil {
		return nil, err
	}
	if err := validateKubernetesIntent(name, desired); err != nil {
		return nil, err
	}
	return out, nil
}

func editKubernetesIntent[T, Spec any, O intentObject[T]](ctx context.Context, s *Service, kind identitystore.PolicyKind, uid string, desired O, spec func(O) *Spec) (identitystore.PolicyRecord, error) {
	return updatePolicy(ctx, s, kind, uid, desired, func(current O) (bool, error) {
		if current.GetDeletionTimestamp() != nil || !policyapi.Live(kubernetesExpiry(spec(current)), time.Now()) {
			return false, status.Error(codes.FailedPrecondition, "intent is expired or pending removal")
		}
		actual, want := spec(current), spec(desired)
		if apiequality.Semantic.DeepEqual(actual, want) {
			return false, nil
		}
		*actual = *want
		return true, nil
	})
}

func removeKubernetesIntent[T any, O intentObject[T]](ctx context.Context, s *Service, kind identitystore.PolicyKind, name, uid string) error {
	if s.policies == nil {
		return errPolicyDatabaseRequired
	}
	if err := checkedPolicyName(name); err != nil {
		return err
	}
	expected, err := parseRecordUID(uid)
	if err != nil {
		return err
	}
	return policyError(ctx, s.policies.PolicyTransaction(ctx, func(tx *identitystore.PolicyTx) error {
		record, err := tx.Policy(kind, name)
		if err != nil {
			return err
		}
		if record.UID != expected {
			return identitystore.ErrPolicyChanged
		}
		object := O(new(T))
		if err := record.Decode(object); err != nil {
			return err
		}
		if object.GetDeletionTimestamp() != nil {
			return nil
		}
		if kind == identitystore.Account {
			if err := tx.RemoveAccountUse(object); err != nil {
				return err
			}
		}
		now := metav1.Now()
		object.SetDeletionTimestamp(&now)
		record.Object, err = json.Marshal(object)
		if err != nil {
			return err
		}
		return tx.Update(&record)
	}))
}

func kubernetesExpiry(spec any) *metav1.Time {
	switch spec := spec.(type) {
	case *policyapi.ManagedServiceAccountSpec:
		return spec.ExpiresAt
	case *policyapi.ServiceAccountGrantSpec:
		return spec.ExpiresAt
	default:
		return nil
	}
}

func validateKubernetesIntent(name string, spec any) error {
	validName := func(s string) bool { return checkedPolicyName(s) == nil }
	validNamespace := func(s string) bool { return len(validation.IsDNS1123Label(s)) == 0 }
	switch spec := spec.(type) {
	case *policyapi.ManagedServiceAccountSpec:
		// The generated EgressCredential and PolicySet both add this prefix.
		if !validName("k8s-account-" + name) {
			return status.Error(codes.InvalidArgument, "account name is too long for its use objects")
		}
	case *policyapi.ServiceAccountGrantSpec:
		if !validName(spec.ServiceAccount.Name) || !validNamespace(spec.ServiceAccount.Namespace) || len(spec.RoleSets) == 0 ||
			slices.ContainsFunc(spec.RoleSets, func(name string) bool { return !validName(name) }) {
			return status.Error(codes.InvalidArgument, "grant must name a ServiceAccount and at least one role set")
		}
	case *policyapi.KubernetesRoleSetSpec:
		if len(spec.Rules) < 1 || len(spec.Rules) > 256 {
			return status.Error(codes.InvalidArgument, "a role set needs 1 to 256 rules")
		}
		for _, rule := range spec.Rules {
			switch rule.Type {
			case "role_binding":
				if rule.Role != nil && rule.Role.Name != "" && (rule.Role.Kind == "Role" || rule.Role.Kind == "ClusterRole") &&
					rule.ClusterRole == "" && len(rule.Namespaces) != 0 &&
					!slices.ContainsFunc(rule.Namespaces, func(ns string) bool { return !validNamespace(ns) }) {
					continue
				}
			case "cluster_role_binding":
				if rule.ClusterRole != "" && rule.Role == nil && len(rule.Namespaces) == 0 {
					continue
				}
			}
			return status.Errorf(codes.InvalidArgument, "invalid %q Kubernetes rule", rule.Type)
		}
	}
	if !policyapi.Live(kubernetesExpiry(spec), time.Now()) {
		return status.Error(codes.InvalidArgument, "expires_at must be in the future")
	}
	return nil
}

func accountRecordMessage(record identitystore.PolicyRecord) (*policypb.ManagedServiceAccount, error) {
	var object policyapi.ManagedServiceAccount
	if err := record.Decode(&object); err != nil {
		return nil, err
	}
	spec, err := resourceproto.Encode(object.Spec, &resourcepb.ManagedServiceAccountSpec{})
	if err != nil {
		return nil, err
	}
	out := &policypb.ManagedServiceAccount{
		Identity: identity(object.ObjectMeta), Spec: spec,
	}
	if object.DeletionTimestamp != nil {
		out.RemovalRequestedAt = timestamppb.New(object.DeletionTimestamp.Time)
	}
	wire, err := resourceproto.Encode(object.Status, &resourcepb.ManagedServiceAccountStatus{})
	if err != nil {
		return nil, err
	}
	out.Conditions = wire.Conditions
	out.Generation = object.Generation
	out.ServiceAccount = wire.ServiceAccount
	return out, nil
}

func (s *Service) GetManagedServiceAccount(ctx context.Context, request *policypb.GetManagedServiceAccountRequest) (*policypb.GetManagedServiceAccountResponse, error) {
	record, err := s.readPolicy(ctx, identitystore.Account, request.GetName(), request.GetCreateIdempotencyKey())
	if err != nil {
		return nil, policyError(ctx, err)
	}
	out, err := accountRecordMessage(record)
	return &policypb.GetManagedServiceAccountResponse{Record: out}, policyError(ctx, err)
}

func (s *Service) CreateManagedServiceAccount(ctx context.Context, request *policypb.CreateManagedServiceAccountRequest) (*policypb.CreateManagedServiceAccountResponse, error) {
	object, err := newKubernetesIntent[policyapi.ManagedServiceAccount](s, request.GetName(), request.GetSpec(), func(object *policyapi.ManagedServiceAccount) *policyapi.ManagedServiceAccountSpec {
		return &object.Spec
	})
	if err != nil {
		return nil, err
	}
	record, err := createPolicy(ctx, s, identitystore.Account, object, request.GetSpec(), request.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	out, err := accountRecordMessage(record)
	return &policypb.CreateManagedServiceAccountResponse{Record: out}, policyError(ctx, err)
}

func (s *Service) UpdateManagedServiceAccount(ctx context.Context, request *policypb.UpdateManagedServiceAccountRequest) (*policypb.UpdateManagedServiceAccountResponse, error) {
	spec := func(object *policyapi.ManagedServiceAccount) *policyapi.ManagedServiceAccountSpec {
		return &object.Spec
	}
	desired, err := newKubernetesIntent[policyapi.ManagedServiceAccount](s, request.GetName(), request.GetSpec(), spec)
	if err != nil {
		return nil, err
	}
	record, err := editKubernetesIntent(ctx, s, identitystore.Account, request.GetRecordUid(), desired, spec)
	if err != nil {
		return nil, err
	}
	out, err := accountRecordMessage(record)
	return &policypb.UpdateManagedServiceAccountResponse{Record: out}, policyError(ctx, err)
}

func (s *Service) DeleteManagedServiceAccount(ctx context.Context, request *policypb.DeleteManagedServiceAccountRequest) (*policypb.DeleteManagedServiceAccountResponse, error) {
	err := removeKubernetesIntent[policyapi.ManagedServiceAccount](ctx, s, identitystore.Account, request.GetName(), request.GetRecordUid())
	return &policypb.DeleteManagedServiceAccountResponse{}, err
}

func grantRecordMessage(record identitystore.PolicyRecord) (*policypb.ServiceAccountGrant, error) {
	var object policyapi.ServiceAccountGrant
	if err := record.Decode(&object); err != nil {
		return nil, err
	}
	spec, err := resourceproto.Encode(object.Spec, &resourcepb.ServiceAccountGrantSpec{})
	if err != nil {
		return nil, err
	}
	out := &policypb.ServiceAccountGrant{
		Identity: identity(object.ObjectMeta), Spec: spec,
	}
	if object.DeletionTimestamp != nil {
		out.RemovalRequestedAt = timestamppb.New(object.DeletionTimestamp.Time)
	}
	wire, err := resourceproto.Encode(object.Status, &resourcepb.ServiceAccountGrantStatus{})
	if err != nil {
		return nil, err
	}
	out.Conditions = wire.Conditions
	out.Generation = object.Generation
	out.MissingRoles = wire.MissingRoles
	return out, nil
}

func (s *Service) GetServiceAccountGrant(ctx context.Context, request *policypb.GetServiceAccountGrantRequest) (*policypb.GetServiceAccountGrantResponse, error) {
	record, err := s.readPolicy(ctx, identitystore.Grant, request.GetName(), request.GetCreateIdempotencyKey())
	if err != nil {
		return nil, policyError(ctx, err)
	}
	out, err := grantRecordMessage(record)
	return &policypb.GetServiceAccountGrantResponse{Record: out}, policyError(ctx, err)
}

func (s *Service) CreateServiceAccountGrant(ctx context.Context, request *policypb.CreateServiceAccountGrantRequest) (*policypb.CreateServiceAccountGrantResponse, error) {
	object, err := newKubernetesIntent[policyapi.ServiceAccountGrant](s, request.GetName(), request.GetSpec(), func(object *policyapi.ServiceAccountGrant) *policyapi.ServiceAccountGrantSpec { return &object.Spec })
	if err != nil {
		return nil, err
	}
	record, err := createPolicy(ctx, s, identitystore.Grant, object, request.GetSpec(), request.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	out, err := grantRecordMessage(record)
	return &policypb.CreateServiceAccountGrantResponse{Record: out}, policyError(ctx, err)
}

func (s *Service) UpdateServiceAccountGrant(ctx context.Context, request *policypb.UpdateServiceAccountGrantRequest) (*policypb.UpdateServiceAccountGrantResponse, error) {
	spec := func(object *policyapi.ServiceAccountGrant) *policyapi.ServiceAccountGrantSpec { return &object.Spec }
	desired, err := newKubernetesIntent[policyapi.ServiceAccountGrant](s, request.GetName(), request.GetSpec(), spec)
	if err != nil {
		return nil, err
	}
	record, err := editKubernetesIntent(ctx, s, identitystore.Grant, request.GetRecordUid(), desired, spec)
	if err != nil {
		return nil, err
	}
	out, err := grantRecordMessage(record)
	return &policypb.UpdateServiceAccountGrantResponse{Record: out}, policyError(ctx, err)
}

func (s *Service) DeleteServiceAccountGrant(ctx context.Context, request *policypb.DeleteServiceAccountGrantRequest) (*policypb.DeleteServiceAccountGrantResponse, error) {
	err := removeKubernetesIntent[policyapi.ServiceAccountGrant](ctx, s, identitystore.Grant, request.GetName(), request.GetRecordUid())
	return &policypb.DeleteServiceAccountGrantResponse{}, err
}

func roleSetRecordMessage(record identitystore.PolicyRecord) (*policypb.KubernetesRoleSet, error) {
	var object policyapi.KubernetesRoleSet
	if err := record.Decode(&object); err != nil {
		return nil, err
	}
	spec, err := resourceproto.Encode(object.Spec, &resourcepb.KubernetesRoleSetSpec{})
	if err != nil {
		return nil, err
	}
	out := &policypb.KubernetesRoleSet{
		Identity: identity(object.ObjectMeta), Spec: spec,
	}
	if object.DeletionTimestamp != nil {
		out.RemovalRequestedAt = timestamppb.New(object.DeletionTimestamp.Time)
	}
	return out, nil
}

func (s *Service) GetKubernetesRoleSet(ctx context.Context, request *policypb.GetKubernetesRoleSetRequest) (*policypb.GetKubernetesRoleSetResponse, error) {
	record, err := s.readPolicy(ctx, identitystore.RoleSet, request.GetName(), request.GetCreateIdempotencyKey())
	if err != nil {
		return nil, policyError(ctx, err)
	}
	out, err := roleSetRecordMessage(record)
	return &policypb.GetKubernetesRoleSetResponse{Record: out}, policyError(ctx, err)
}

func (s *Service) CreateKubernetesRoleSet(ctx context.Context, request *policypb.CreateKubernetesRoleSetRequest) (*policypb.CreateKubernetesRoleSetResponse, error) {
	object, err := newKubernetesIntent[policyapi.KubernetesRoleSet](s, request.GetName(), request.GetSpec(), func(object *policyapi.KubernetesRoleSet) *policyapi.KubernetesRoleSetSpec { return &object.Spec })
	if err != nil {
		return nil, err
	}
	record, err := createPolicy(ctx, s, identitystore.RoleSet, object, request.GetSpec(), request.GetIdempotencyKey())
	if err != nil {
		return nil, err
	}
	out, err := roleSetRecordMessage(record)
	return &policypb.CreateKubernetesRoleSetResponse{Record: out}, policyError(ctx, err)
}

func (s *Service) UpdateKubernetesRoleSet(ctx context.Context, request *policypb.UpdateKubernetesRoleSetRequest) (*policypb.UpdateKubernetesRoleSetResponse, error) {
	spec := func(object *policyapi.KubernetesRoleSet) *policyapi.KubernetesRoleSetSpec { return &object.Spec }
	desired, err := newKubernetesIntent[policyapi.KubernetesRoleSet](s, request.GetName(), request.GetSpec(), spec)
	if err != nil {
		return nil, err
	}
	record, err := editKubernetesIntent(ctx, s, identitystore.RoleSet, request.GetRecordUid(), desired, spec)
	if err != nil {
		return nil, err
	}
	out, err := roleSetRecordMessage(record)
	return &policypb.UpdateKubernetesRoleSetResponse{Record: out}, policyError(ctx, err)
}

func (s *Service) DeleteKubernetesRoleSet(ctx context.Context, request *policypb.DeleteKubernetesRoleSetRequest) (*policypb.DeleteKubernetesRoleSetResponse, error) {
	err := removeKubernetesIntent[policyapi.KubernetesRoleSet](ctx, s, identitystore.RoleSet, request.GetName(), request.GetRecordUid())
	return &policypb.DeleteKubernetesRoleSetResponse{}, err
}
