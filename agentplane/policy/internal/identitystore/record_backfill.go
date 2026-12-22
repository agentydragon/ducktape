package identitystore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	kubernetespb "github.com/agentydragon/ducktape/agentplane/proto/kubernetes"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// recordBackfill fills `record` for the rows written before migration 36's writers stored it. It reads
// `object` in the Kubernetes-object spelling those writers stored, without the policy API types, so it
// keeps working once they are deleted. A field the record cannot carry fails the migration rather than
// stay in the JSON alone.
var recordBackfill = goose.NewGoMigration(38, &goose.GoFunc{RunTx: BackfillRecords}, nil)

// BackfillRecords is migration 38's body. Tests run it again on rows they store without a record proto, since Goose
// refuses to reapply 38 below a later applied migration.
func BackfillRecords(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT kind, uid, object FROM policy_object WHERE record IS NULL FOR UPDATE`)
	if err != nil {
		return err
	}
	defer rows.Close()
	records := map[uuid.UUID][]byte{}
	for rows.Next() {
		var kind PolicyKind
		var uid uuid.UUID
		var object []byte
		if err := rows.Scan(&kind, &uid, &object); err != nil {
			return err
		}
		message, err := legacyRecord(kind, object)
		if err != nil {
			return fmt.Errorf("%s %s: %w", kind, uid, err)
		}
		if records[uid], err = proto.Marshal(message); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for uid, record := range records {
		if _, err := tx.ExecContext(ctx, `UPDATE policy_object SET record = $1 WHERE uid = $2`, record, uid); err != nil {
			return fmt.Errorf("%s: %w", uid, err)
		}
	}
	return nil
}

// legacyObject is a stored `object`.
type legacyObject struct {
	Metadata legacyMetadata  `json:"metadata"`
	Spec     json.RawMessage `json:"spec"`
	Status   json.RawMessage `json:"status"`
	// Dropped: the row's kind column says the type.
	APIVersion json.RawMessage `json:"apiVersion"`
	Kind       json.RawMessage `json:"kind"`
}

type legacyMetadata struct {
	Generation      int64             `json:"generation"`
	Labels          map[string]string `json:"labels"`
	Annotations     map[string]string `json:"annotations"`
	OwnerReferences []legacyOwner     `json:"ownerReferences"`
	// Dropped: name and UID are the row's columns, the resource version is its revision, every row is
	// in the service's namespace, the name prefix only named the row, and nothing reads the creation time.
	Name              json.RawMessage `json:"name"`
	UID               json.RawMessage `json:"uid"`
	ResourceVersion   json.RawMessage `json:"resourceVersion"`
	Namespace         json.RawMessage `json:"namespace"`
	GenerateName      json.RawMessage `json:"generateName"`
	CreationTimestamp json.RawMessage `json:"creationTimestamp"`
}

type legacyOwner struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	UID        string `json:"uid"`
	Controller bool   `json:"controller"`
	// Dropped: it only steers Kubernetes garbage collection, which never sees these rows.
	BlockOwnerDeletion json.RawMessage `json:"blockOwnerDeletion"`
}

// The annotations of a binding created by a keyed GrantIdentityPolicyBinding, as stored.
const (
	legacyIdempotencyKey = "agentplane.allegedly.works/idempotency-key"
	legacyRequestDigest  = "agentplane.allegedly.works/request-digest"
)

func legacyRecord(kind PolicyKind, object []byte) (proto.Message, error) {
	decoder := json.NewDecoder(bytes.NewReader(object))
	decoder.DisallowUnknownFields()
	var doc legacyObject
	if err := decoder.Decode(&doc); err != nil {
		return nil, err
	}
	meta := doc.Metadata
	var owners []*kubernetespb.OwnerReference
	for _, owner := range meta.OwnerReferences {
		owners = append(owners, &kubernetespb.OwnerReference{
			ApiVersion: owner.APIVersion, Kind: owner.Kind, Name: owner.Name, Uid: owner.UID, Controller: owner.Controller,
		})
	}
	if kind != Binding && (len(meta.Labels) != 0 || len(meta.Annotations) != 0) {
		return nil, errors.New("only PolicyBindings store labels and annotations")
	}
	if kind != Binding && doc.Status != nil {
		return nil, errors.New("only PolicyBindings store a status")
	}
	switch kind {
	case Binding:
		grant, err := legacyGrant(meta.Annotations)
		if err != nil {
			return nil, err
		}
		spec, err := legacyMessage(doc.Spec, &resourcepb.PolicyBindingSpec{})
		if err != nil {
			return nil, fmt.Errorf("spec: %w", err)
		}
		state, err := legacyMessage(doc.Status, &resourcepb.Status{})
		if err != nil {
			return nil, fmt.Errorf("status: %w", err)
		}
		return &recordspb.PolicyBinding{
			Generation: meta.Generation, Labels: meta.Labels, OwnerReferences: owners, Spec: spec, Status: state, Grant: grant,
		}, nil
	case Set:
		spec, err := legacyMessage(doc.Spec, &resourcepb.PolicySetSpec{})
		if err != nil {
			return nil, fmt.Errorf("spec: %w", err)
		}
		return &recordspb.PolicySet{Generation: meta.Generation, OwnerReferences: owners, Spec: spec}, nil
	case Credential:
		spec, err := legacyMessage(doc.Spec, &policypb.EgressCredentialSpec{})
		if err != nil {
			return nil, fmt.Errorf("spec: %w", err)
		}
		return &recordspb.EgressCredential{Generation: meta.Generation, OwnerReferences: owners, Spec: spec}, nil
	default:
		return nil, fmt.Errorf("kind %s has no stored form", kind)
	}
}

// legacyMessage reads a stored spec or status, whose JSON names its message shares. An absent one is
// the empty message, as the writers store it.
func legacyMessage[M proto.Message](stored json.RawMessage, message M) (M, error) {
	if stored == nil {
		return message, nil
	}
	return message, protojson.Unmarshal(stored, message)
}

func legacyGrant(annotations map[string]string) (*recordspb.KeyedRequest, error) {
	if len(annotations) == 0 {
		return nil, nil
	}
	key, digest := annotations[legacyIdempotencyKey], annotations[legacyRequestDigest]
	if len(annotations) != 2 || key == "" || digest == "" {
		return nil, errors.New("binding annotations other than a keyed grant have no stored form")
	}
	return &recordspb.KeyedRequest{IdempotencyKey: key, RequestDigest: digest}, nil
}
