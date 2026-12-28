package rpc

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// storedPolicy is the records.proto message of one policy record kind.
type storedPolicy interface {
	*recordspb.PolicySet | *recordspb.PolicyBinding | *recordspb.EgressCredential
	proto.Message
	GetGeneration() int64
	resolution.Ownership
}

func storedAs[M storedPolicy](record identitystore.PolicyRecord) (M, error) {
	stored, ok := record.Proto.(M)
	if !ok {
		return stored, fmt.Errorf("%s %q: record proto is %T", record.Kind, record.Name, record.Proto)
	}
	return stored, nil
}

// nextGeneration counts a spec change, as Kubernetes did for the former policy objects.
func nextGeneration(stored proto.Message) {
	switch stored := stored.(type) {
	case *recordspb.PolicySet:
		stored.Generation++
	case *recordspb.PolicyBinding:
		stored.Generation++
	case *recordspb.EgressCredential:
		stored.Generation++
	}
}

// newRecord is a record's first generation; Insert assigns its revision.
func newRecord(kind identitystore.PolicyKind, name string, stored proto.Message) identitystore.PolicyRecord {
	return identitystore.PolicyRecord{Kind: kind, Name: name, UID: uuid.New(), Proto: stored}
}

// Records keep no namespace: every policy record is in the policy namespace.
func resourceIdentity(record identitystore.PolicyRecord, namespace string) *policypb.PolicyResourceIdentity {
	return &policypb.PolicyResourceIdentity{Namespace: namespace, Name: record.Name, Uid: record.UID.String()}
}

func resourceVersion(record identitystore.PolicyRecord) string {
	return strconv.FormatInt(record.Revision, 10)
}

func setMessage(record identitystore.PolicyRecord, namespace string) (*policypb.PolicySet, error) {
	stored, err := storedAs[*recordspb.PolicySet](record)
	if err != nil {
		return nil, err
	}
	spec, err := grants.Typed(stored.GetSpec())
	if err != nil {
		return nil, fmt.Errorf("encode PolicySet %q: %w", record.Name, err)
	}
	return &policypb.PolicySet{
		Identity: resourceIdentity(record, namespace), Generation: stored.GetGeneration(),
		Spec: spec, ResourceVersion: resourceVersion(record),
	}, nil
}

// PolicyBindingMessage is a stored binding as PolicyService serves it.
func PolicyBindingMessage(record identitystore.PolicyRecord, namespace string) (*policypb.PolicyBinding, error) {
	stored, err := storedAs[*recordspb.PolicyBinding](record)
	if err != nil {
		return nil, err
	}
	message := &policypb.PolicyBinding{
		Identity: resourceIdentity(record, namespace), Generation: stored.GetGeneration(), Labels: stored.GetLabels(),
		OwnerReferences: stored.GetOwnerReferences(), EnvironmentOwner: stored.GetEnvironmentOwner(),
		Spec: stored.GetSpec(), Status: stored.GetStatus(),
		ResourceVersion: resourceVersion(record),
	}
	if record.IdentityUID.Valid && stored.GetSpec().GetSubject().GetIdentity() != nil {
		message.SubjectIdentityUid = record.IdentityUID.UUID.String()
	}
	return message, nil
}

func credentialMessage(record identitystore.PolicyRecord, namespace string) (*policypb.EgressCredential, error) {
	stored, err := storedAs[*recordspb.EgressCredential](record)
	if err != nil {
		return nil, err
	}
	return &policypb.EgressCredential{
		Identity: resourceIdentity(record, namespace), Generation: stored.GetGeneration(),
		Spec: stored.GetSpec(), ResourceVersion: resourceVersion(record),
	}, nil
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
