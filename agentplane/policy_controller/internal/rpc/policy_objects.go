package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type policyObject interface {
	metav1.Object
}

func recordObject[O policyObject](object O, kind identitystore.PolicyKind) (identitystore.PolicyRecord, error) {
	uid, err := uuid.Parse(string(object.GetUID()))
	if err != nil {
		return identitystore.PolicyRecord{}, fmt.Errorf("invalid %s %q UID: %w", kind, object.GetName(), err)
	}
	doc, err := json.Marshal(object)
	return identitystore.PolicyRecord{Kind: kind, Name: object.GetName(), UID: uid, Object: doc}, err
}

func decodeRecords[T any, O interface {
	*T
	policyObject
}](records []identitystore.PolicyRecord) ([]T, error) {
	items := make([]T, len(records))
	for i, record := range records {
		if err := record.Decode(O(&items[i])); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func (s *Service) listSets(ctx context.Context) ([]policyapi.PolicySet, error) {
	if kubePolicyFixtures && s.policies == nil {
		var list policyapi.PolicySetList
		err := s.objects.List(ctx, &list, client.InNamespace(s.namespace))
		return list.Items, err
	}
	records, err := s.policies.Policies(ctx, identitystore.Set)
	if err != nil {
		return nil, err
	}
	return decodeRecords[policyapi.PolicySet](records)
}

func newPolicyMeta(namespace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Namespace: namespace, Name: name, UID: types.UID(uuid.NewString()),
		Generation: 1, CreationTimestamp: metav1.Now(),
	}
}

func decodeSpec(wire proto.Message, out any) error {
	data, err := protojson.Marshal(wire)
	if err == nil {
		err = json.Unmarshal(data, out)
	}
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid policy: %v", err)
	}
	return nil
}

func policyError(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, identitystore.ErrPolicyNotFound):
		return status.Error(codes.NotFound, "policy record not found")
	case errors.Is(err, identitystore.ErrNotFound), errors.Is(err, identitystore.ErrChanged):
		return errIdentityNotFound
	case errors.Is(err, identitystore.ErrPolicyChanged):
		return status.Error(codes.Aborted, "policy record changed")
	case errors.Is(err, identitystore.ErrPolicyExists):
		return status.Error(codes.AlreadyExists, "policy record already exists")
	case status.Code(err) != codes.Unknown:
		return err
	default:
		return unavailable(ctx, err)
	}
}
