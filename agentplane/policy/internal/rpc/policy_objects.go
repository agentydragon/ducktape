package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"

	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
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
	if err != nil {
		return identitystore.PolicyRecord{}, err
	}
	stored, err := StoredPolicy(object)
	if err != nil {
		return identitystore.PolicyRecord{}, fmt.Errorf("store %s %q: %w", kind, object.GetName(), err)
	}
	return identitystore.PolicyRecord{Kind: kind, Name: object.GetName(), UID: uid, Object: doc, Proto: stored}, nil
}

// StoredPolicy is the records.proto message of object. Metadata that it cannot carry is refused,
// so no write keeps a fact in the JSON alone.
func StoredPolicy(object metav1.Object) (proto.Message, error) {
	if len(object.GetFinalizers()) != 0 || object.GetDeletionTimestamp() != nil || len(object.GetManagedFields()) != 0 {
		return nil, errors.New("finalizers, deletion timestamps and managed fields have no stored form")
	}
	owners := ownerReferences(object.GetOwnerReferences())
	if _, binding := object.(*policyapi.PolicyBinding); !binding && (len(object.GetLabels()) != 0 || len(object.GetAnnotations()) != 0) {
		return nil, errors.New("only PolicyBindings store labels and annotations")
	}
	switch obj := object.(type) {
	case *policyapi.PolicyBinding:
		grant, err := storedGrant(obj.Annotations)
		if err != nil {
			return nil, err
		}
		spec, err := resourceproto.Encode(obj.Spec, &resourcepb.PolicyBindingSpec{})
		if err != nil {
			return nil, err
		}
		state, err := resourceproto.Encode(obj.Status, &resourcepb.Status{})
		if err != nil {
			return nil, err
		}
		return &recordspb.PolicyBinding{
			Generation: obj.Generation, Labels: obj.Labels, OwnerReferences: owners,
			Spec: spec, Status: state, Grant: grant,
		}, nil
	case *policyapi.PolicySet:
		spec, err := resourceproto.Encode(obj.Spec, &resourcepb.PolicySetSpec{})
		if err != nil {
			return nil, err
		}
		return &recordspb.PolicySet{Generation: obj.Generation, OwnerReferences: owners, Spec: spec}, nil
	case *egressapi.EgressCredential:
		spec, err := resourceproto.Encode(obj.Spec, &policypb.EgressCredentialSpec{})
		if err != nil {
			return nil, err
		}
		return &recordspb.EgressCredential{Generation: obj.Generation, OwnerReferences: owners, Spec: spec}, nil
	default:
		return nil, fmt.Errorf("%T is not a policy record", object)
	}
}

// DecodePolicy builds the API object of a stored record from its records.proto message and the
// row's columns. Records keep no namespace: every policy record is in the policy namespace.
func DecodePolicy(record identitystore.PolicyRecord, namespace string, out policyObject) error {
	meta := metav1.ObjectMeta{
		Namespace: namespace, Name: record.Name, UID: types.UID(record.UID.String()),
		ResourceVersion: strconv.FormatInt(record.Revision, 10),
	}
	var err error
	switch obj := out.(type) {
	case *policyapi.PolicyBinding:
		stored, ok := record.Proto.(*recordspb.PolicyBinding)
		if !ok {
			return fmt.Errorf("decode %s %q: record proto is %T", record.Kind, record.Name, record.Proto)
		}
		meta.Generation, meta.Labels = stored.GetGeneration(), maps.Clone(stored.GetLabels())
		meta.OwnerReferences = apiOwnerReferences(stored.GetOwnerReferences())
		if grant := stored.GetGrant(); grant != nil {
			meta.Annotations = map[string]string{
				idempotencyKeyAnnotation: grant.GetIdempotencyKey(), requestDigestAnnotation: grant.GetRequestDigest(),
			}
		}
		*obj = policyapi.PolicyBinding{ObjectMeta: meta, Status: apiStatus(stored.GetStatus())}
		err = resourceproto.Decode(stored.GetSpec(), &obj.Spec)
	case *policyapi.PolicySet:
		stored, ok := record.Proto.(*recordspb.PolicySet)
		if !ok {
			return fmt.Errorf("decode %s %q: record proto is %T", record.Kind, record.Name, record.Proto)
		}
		meta.Generation, meta.OwnerReferences = stored.GetGeneration(), apiOwnerReferences(stored.GetOwnerReferences())
		*obj = policyapi.PolicySet{ObjectMeta: meta}
		err = resourceproto.Decode(stored.GetSpec(), &obj.Spec)
	case *egressapi.EgressCredential:
		stored, ok := record.Proto.(*recordspb.EgressCredential)
		if !ok {
			return fmt.Errorf("decode %s %q: record proto is %T", record.Kind, record.Name, record.Proto)
		}
		meta.Generation, meta.OwnerReferences = stored.GetGeneration(), apiOwnerReferences(stored.GetOwnerReferences())
		*obj = egressapi.EgressCredential{ObjectMeta: meta}
		err = resourceproto.Decode(stored.GetSpec(), &obj.Spec)
	default:
		return fmt.Errorf("%T is not a policy record", out)
	}
	if err != nil {
		return fmt.Errorf("decode %s %q: %w", record.Kind, record.Name, err)
	}
	return nil
}

// apiStatus copies a stored binding status field by field: resourceproto.Decode cannot, since
// protojson writes the int64 observedGeneration as a JSON string, which encoding/json refuses.
func apiStatus(stored *resourcepb.Status) policyapi.Status {
	var out policyapi.Status
	for _, condition := range stored.GetConditions() {
		decoded := metav1.Condition{
			Type: condition.GetType(), Status: metav1.ConditionStatus(condition.GetStatus()),
			ObservedGeneration: condition.GetObservedGeneration(), Reason: condition.GetReason(), Message: condition.GetMessage(),
		}
		if at := condition.GetLastTransitionTime(); at != nil {
			decoded.LastTransitionTime = metav1.Unix(at.GetSeconds(), int64(at.GetNanos()))
		}
		out.Conditions = append(out.Conditions, decoded)
	}
	for _, role := range stored.GetMissingRoles() {
		out.MissingRoles = append(out.MissingRoles, policyapi.MissingRole{Namespace: role.GetNamespace(), Kind: role.GetKind(), Name: role.GetName()})
	}
	return out
}

func apiOwnerReferences(refs []*kubernetespb.OwnerReference) []metav1.OwnerReference {
	var owners []metav1.OwnerReference
	for _, owner := range refs {
		ref := metav1.OwnerReference{
			APIVersion: owner.GetApiVersion(), Kind: owner.GetKind(), Name: owner.GetName(), UID: types.UID(owner.GetUid()),
		}
		if owner.GetController() {
			ref.Controller = new(true)
		}
		owners = append(owners, ref)
	}
	return owners
}

func ownerReferences(refs []metav1.OwnerReference) []*kubernetespb.OwnerReference {
	var owners []*kubernetespb.OwnerReference
	for _, owner := range refs {
		owners = append(owners, &kubernetespb.OwnerReference{
			ApiVersion: owner.APIVersion, Kind: owner.Kind, Name: owner.Name, Uid: string(owner.UID),
			Controller: owner.Controller != nil && *owner.Controller,
		})
	}
	return owners
}

// storedGrant reads the idempotency record of a keyed GrantIdentityPolicyBinding, the only
// annotations a binding carries.
func storedGrant(annotations map[string]string) (*recordspb.KeyedRequest, error) {
	if len(annotations) == 0 {
		return nil, nil
	}
	key, digest := annotations[idempotencyKeyAnnotation], annotations[requestDigestAnnotation]
	if len(annotations) != 2 || key == "" || digest == "" {
		return nil, errors.New("binding annotations other than a keyed grant have no stored form")
	}
	return &recordspb.KeyedRequest{IdempotencyKey: key, RequestDigest: digest}, nil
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

type storedBinding struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              storedBindingSpec `json:"spec"`
	Status            policyapi.Status  `json:"status,omitempty"`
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
		return json.Marshal(storedBinding{
			TypeMeta: obj.TypeMeta, ObjectMeta: obj.ObjectMeta, Status: obj.Status,
			Spec: storedBindingSpec{Subject: dst, ExpiresAt: obj.Spec.ExpiresAt, PolicySetRefs: pins},
		})
	default:
		return json.Marshal(object)
	}
}

func decodeRecords[T any, O interface {
	*T
	policyObject
}](records []identitystore.PolicyRecord, namespace string) ([]T, error) {
	items := make([]T, len(records))
	for i, record := range records {
		if err := DecodePolicy(record, namespace, O(&items[i])); err != nil {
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
	return decodeRecords[policyapi.PolicySet](records, s.namespace)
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
