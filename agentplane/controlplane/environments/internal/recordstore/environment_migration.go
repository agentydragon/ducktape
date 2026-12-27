package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/createintent"
	legacy "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/legacy"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// decodeLegacyEnvironment is confined to migrations from the former JSON object column.
func decodeLegacyEnvironment(raw []byte, dst *environmentapi.Environment) error {
	var old struct {
		Metadata metav1.ObjectMeta                `json:"metadata"`
		Spec     environmentapi.EnvironmentSpec   `json:"spec"`
		Status   environmentapi.EnvironmentStatus `json:"status"`
	}
	if err := json.Unmarshal(raw, &old); err != nil {
		return err
	}
	m := old.Metadata
	*dst = environmentapi.Environment{
		Namespace: m.Namespace, Name: m.Name, UID: m.UID, Revision: m.ResourceVersion, Generation: m.Generation,
		CreationTimestamp: m.CreationTimestamp, DeletionTimestamp: m.DeletionTimestamp,
		Labels: m.Labels, Annotations: m.Annotations, Spec: old.Spec, Status: old.Status,
	}
	const legacyPreset = "agentplane.allegedly.works/preset"
	if preset, ok := dst.Labels[legacyPreset]; ok {
		dst.Preset = &preset
		delete(dst.Labels, legacyPreset)
	}
	return nil
}

// Migrate the small live inventory, never a history of past Environments.
// Lock each parent before reading its object. Close the cursor before issuing
// writes on the transaction's connection.
func backfillEnvironments(ctx context.Context, tx *sql.Tx) error {
	q := sqlcdb.New(tx)
	rows, err := legacy.New(tx).LockUnprojectedEnvironments(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var s environmentapi.Environment
		if err := decodeLegacyEnvironment(row.Object, &s); err != nil {
			return fmt.Errorf("environment %s: %w", row.UID, err)
		}
		if string(s.UID) != row.UID {
			return fmt.Errorf("environment %s: inconsistent stored UID", row.UID)
		}
		if err := projectEnvironment(ctx, q, &s); err != nil {
			return fmt.Errorf("project environment %s: %w", s.UID, err)
		}
		if err := projectReceipt(ctx, q, &s); err != nil {
			return fmt.Errorf("project receipt %s: %w", s.UID, err)
		}
	}
	return nil
}

// Only current service receipts with an exact initial Identity pin can
// authorize retries. Leave unrecognized legacy receipts on their original row.
func projectReceipt(ctx context.Context, q *sqlcdb.Queries, s *environmentapi.Environment) error {
	raw := s.Annotations[environmentapi.CreateIntentAnnotation]
	if raw == "" {
		return nil
	}
	r, request := createintent.Decode(raw)
	if r == nil || r.Actor.ServiceSPIFFEID == "" {
		return nil
	}
	identity, err := uuid.Parse(r.IdentityUID)
	if err != nil || identity.String() != r.IdentityUID {
		return nil
	}
	binary, err := proto.Marshal(request)
	if err != nil {
		return err
	}
	return q.ProjectCreateReceipt(ctx, sqlcdb.ProjectCreateReceiptParams{
		EnvironmentUID: string(s.UID), CreatorSpiffeID: r.Actor.ServiceSPIFFEID, InitialIdentityUID: r.IdentityUID, RequestProto: binary,
	})
}

// Run after object-only writers retire. Check receipts independently: a dual
// writer can restore the spec of a legacy create without writing its receipt.
func catchUpEnvironments(ctx context.Context, tx *sql.Tx) error {
	q := sqlcdb.New(tx)
	rows, err := legacy.New(tx).LockEnvironmentInventory(ctx)
	if err != nil {
		return err
	}
	// Read child tables in fresh statements after any parent lock waits.
	if err := backfillEnvironments(ctx, tx); err != nil {
		return err
	}
	for _, row := range rows {
		ok, err := q.HasEnvironmentLifecycle(ctx, row.UID)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("environment %s: missing lifecycle", row.UID)
		}
		var s environmentapi.Environment
		if err := decodeLegacyEnvironment(row.Object, &s); err != nil {
			return fmt.Errorf("environment %s: %w", row.UID, err)
		}
		if string(s.UID) != row.UID {
			return fmt.Errorf("environment %s: inconsistent stored UID", row.UID)
		}
		if err := checkReceipt(ctx, q, &s, true); err != nil {
			return fmt.Errorf("environment %s: %w", row.UID, err)
		}
	}
	return nil
}

func checkReceipt(ctx context.Context, q *sqlcdb.Queries, s *environmentapi.Environment, backfill bool) error {
	stored, err := q.GetEnvironmentReceipt(ctx, string(s.UID))
	if err == sql.ErrNoRows && backfill {
		return projectReceipt(ctx, q, s)
	}
	if err != nil {
		return err
	}
	r, request := createintent.Decode(s.Annotations[environmentapi.CreateIntentAnnotation])
	var decoded environmentpb.CreateEnvironmentRequest
	if r == nil || r.Actor.ServiceSPIFFEID == "" || r.Actor.ServiceSPIFFEID != stored.CreatorSpiffeID ||
		r.IdentityUID != stored.InitialIdentityUID || proto.Unmarshal(stored.RequestProto, &decoded) != nil ||
		!proto.Equal(request, &decoded) {
		return fmt.Errorf("conflicting create receipt")
	}
	return nil
}

// Run after annotation writers retire. Never grant retry rights during cleanup.
func removeCreateAnnotations(ctx context.Context, tx *sql.Tx) error {
	q := sqlcdb.New(tx)
	rows, err := legacy.New(tx).LockEnvironmentInventory(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var s environmentapi.Environment
		if err := decodeLegacyEnvironment(row.Object, &s); err != nil {
			return fmt.Errorf("environment %s: %w", row.UID, err)
		}
		if _, ok := s.Annotations[environmentapi.CreateIntentAnnotation]; !ok {
			continue
		}
		if string(s.UID) != row.UID {
			return fmt.Errorf("environment %s: inconsistent stored UID", row.UID)
		}
		if err := checkReceipt(ctx, q, &s, false); err != nil {
			return fmt.Errorf("environment %s: cannot retire create annotation: %w", row.UID, err)
		}
		delete(s.Annotations, environmentapi.CreateIntentAnnotation)
		object, err := withoutReceipt(row.Object, s.Annotations)
		if err != nil {
			return err
		}
		if err := legacy.New(tx).RetireCreateAnnotation(ctx, object, row.UID); err != nil {
			return err
		}
		// Updating object invalidates the spec and its children.
		if err := projectEnvironment(ctx, q, &s); err != nil {
			return err
		}
		if err := postgres.Notify(ctx, tx, Channel, key(s.Namespace, s.Name)); err != nil {
			return err
		}
	}
	return nil
}

// Preserve unknown fields and escaped NULs, which a jsonb rewrite would reject.
func withoutReceipt(raw []byte, annotations map[string]string) ([]byte, error) {
	var object, metadata map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(object["metadata"], &metadata); err != nil {
		return nil, err
	}
	if len(annotations) == 0 {
		delete(metadata, "annotations")
	} else {
		value, err := json.Marshal(annotations)
		if err != nil {
			return nil, err
		}
		metadata["annotations"] = value
	}
	value, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	object["metadata"] = value
	return json.Marshal(object)
}
