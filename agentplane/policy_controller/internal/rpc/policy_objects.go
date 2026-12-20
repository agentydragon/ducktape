package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type policyObject interface {
	metav1.Object
}

func recordObject[O policyObject](object O, kind identitystore.PolicyKind) (identitystore.PolicyRecord, error) {
	uid, err := uuid.Parse(string(object.GetUID()))
	if err != nil {
		return identitystore.PolicyRecord{}, fmt.Errorf("invalid %s %q UID: %w", kind, object.GetName(), err)
	}
	doc, err := marshalPolicy(object)
	return identitystore.PolicyRecord{Kind: kind, Name: object.GetName(), UID: uid, Object: doc}, err
}

// Admission accepts names, but the JSON types used for new grant specs
// cannot carry them. Keep resource metadata and status in their API types.
type storedPin struct {
	UID uuid.UUID `json:"uid"`
}

type storedSubject struct {
	Namespace string     `json:"namespace,omitempty"`
	Name      string     `json:"name,omitempty"`
	Identity  *storedPin `json:"identity,omitempty"`
}

type storedBindingSpec struct {
	Subject       storedSubject `json:"subject"`
	ExpiresAt     *metav1.Time  `json:"expiresAt,omitempty"`
	PolicySetRefs []storedPin   `json:"policySetRefs"`
}

type storedGrantSpec struct {
	ServiceAccount policyapi.ServiceAccountTarget `json:"serviceAccount"`
	ExpiresAt      *metav1.Time                   `json:"expiresAt,omitempty"`
	RoleSetRefs    []storedPin                    `json:"roleSetRefs"`
}

type storedGrant[S storedBindingSpec | storedGrantSpec, T policyapi.Status | policyapi.ServiceAccountGrantStatus] struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              S `json:"spec"`
	Status            T `json:"status,omitempty"`
}

func checkedPin(name, raw string) (storedPin, error) {
	uid, err := parseRecordUID(raw)
	if err != nil || name != "" || raw != uid.String() {
		return storedPin{}, fmt.Errorf("expected a canonical UID-only grant reference")
	}
	return storedPin{UID: uid}, nil
}

func storedPins(refs []policyapi.SetReference) ([]storedPin, error) {
	if len(refs) == 0 {
		return nil, fmt.Errorf("grant requires at least one pinned set")
	}
	pins := make([]storedPin, len(refs))
	for i, ref := range refs {
		pin, err := checkedPin(ref.Name, ref.UID)
		if err != nil {
			return nil, fmt.Errorf("set reference %d: %w", i, err)
		}
		pins[i] = pin
	}
	return pins, nil
}

func marshalPolicy(object policyObject) ([]byte, error) {
	switch obj := object.(type) {
	case *policyapi.PolicyBinding:
		pins, err := storedPins(obj.Spec.PolicySetRefs)
		if err != nil {
			return nil, err
		}
		subject := obj.Spec.Subject
		dst := storedSubject{Namespace: subject.Namespace, Name: subject.Name}
		if id := subject.Identity; id != nil {
			pin, err := checkedPin(id.Name, id.UID)
			if err != nil {
				return nil, err
			}
			dst.Identity = &pin
		}
		return json.Marshal(storedGrant[storedBindingSpec, policyapi.Status]{
			TypeMeta: obj.TypeMeta, ObjectMeta: obj.ObjectMeta, Status: obj.Status,
			Spec: storedBindingSpec{Subject: dst, ExpiresAt: obj.Spec.ExpiresAt, PolicySetRefs: pins},
		})
	case *policyapi.ServiceAccountGrant:
		pins, err := storedPins(obj.Spec.RoleSetRefs)
		if err != nil {
			return nil, err
		}
		return json.Marshal(storedGrant[storedGrantSpec, policyapi.ServiceAccountGrantStatus]{
			TypeMeta: obj.TypeMeta, ObjectMeta: obj.ObjectMeta, Status: obj.Status,
			Spec: storedGrantSpec{ServiceAccount: obj.Spec.ServiceAccount, ExpiresAt: obj.Spec.ExpiresAt, RoleSetRefs: pins},
		})
	default:
		return json.Marshal(object)
	}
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
	if err := resourceproto.Decode(wire, out); err != nil {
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
