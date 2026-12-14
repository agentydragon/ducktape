// Temporary offline migration. Remove after staging cutover.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const namespace = "agentplane-staging"

type allocation struct {
	Volume recordstore.Volume
	Claim  recordstore.ClaimPin
}

type plan struct {
	Name, UID, Version string
	Slots              []allocation
}

func main() {
	name := flag.String("environment", "", "staging Environment name")
	apply := flag.String("apply", "", "digest from a reviewed preview")
	flag.Parse()
	if *name == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	objects, err := client.New(ctrl.GetConfigOrDie(), client.Options{})
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	url := os.Getenv("ENVIRONMENTS_DATABASE_URL")
	if url == "" {
		log.Fatal("ENVIRONMENTS_DATABASE_URL required")
	}
	db, err := postgres.Open(ctx, url, 2, 1)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	p, digest, err := adopt(ctx, db, objects, *name, *apply)
	if err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(p); err != nil {
		log.Fatal(err)
	}
	if *apply == "" {
		fmt.Println("Preview digest:", digest)
	} else {
		fmt.Println("Committed:", digest)
	}
}

func inspect(ctx context.Context, objects client.Reader, sb *sandboxapi.Sandbox, purpose recordstore.VolumePurpose, name, uid string, layout templatespec.VolumeLayout) (allocation, error) {
	suffix, annotation := "-state", "agentplane.allegedly.works/state-volume-record"
	if purpose == recordstore.Workspace {
		suffix, annotation = "-workspace", "agentplane.allegedly.works/workspace-record"
	}
	if uid == "" || name != sb.Name+suffix {
		return allocation{}, errors.New("missing or unexpected claim binding")
	}
	var pvc corev1.PersistentVolumeClaim
	if err := objects.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &pvc); err != nil {
		return allocation{}, err
	}
	var creation struct{ Layout templatespec.VolumeLayout }
	if string(pvc.UID) != uid || pvc.Labels[reference.SandboxUIDLabel] != string(sb.UID) || pvc.Labels[reference.SandboxLabel] != sb.Name ||
		len(pvc.OwnerReferences) != 0 || !pvc.DeletionTimestamp.IsZero() || pvc.Status.Phase != corev1.ClaimBound || pvc.Spec.VolumeName == "" ||
		json.Unmarshal([]byte(pvc.Annotations[annotation]), &creation) != nil || creation.Layout != layout {
		return allocation{}, fmt.Errorf("%s: expected the original, bound Sandbox claim and layout", name)
	}
	size, ok := pvc.Spec.Resources.Requests.Storage().AsInt64()
	class := pvc.Spec.StorageClassName
	if !ok || size <= 0 || class == nil || *class == "" || len(pvc.Spec.AccessModes) != 1 || pvc.Spec.AccessModes[0] != corev1.ReadWriteOnce ||
		(templatespec.ClaimMode(pvc.Spec) == corev1.PersistentVolumeBlock) != (layout.Type == templatespec.BlockFilesystem) {
		return allocation{}, fmt.Errorf("%s: unsupported storage request", name)
	}
	id, err := uuid.Parse(uid)
	if err != nil {
		return allocation{}, err
	}
	// Stable across previews; independent of the PVC name.
	v := recordstore.Volume{UID: uuid.NewSHA1(id, []byte("agentplane/staging/volume")), Purpose: purpose, Layout: layout, StorageClass: *class, CapacityBytes: size}
	return allocation{Volume: v, Claim: recordstore.ClaimPin{Namespace: namespace, Name: name, UID: uid}}, nil
}

func adopt(ctx context.Context, db *sql.DB, objects client.Reader, name, apply string) (plan, string, error) {
	p := plan{Name: name}
	var digest string
	err := postgres.Transaction(ctx, db, sql.TxOptions{ReadOnly: apply == ""}, func(tx *sql.Tx) error {
		query := `SELECT s.uid::text,s.resource_version::text,s.object,t.spec
 FROM sandbox_record s JOIN environment_template t ON t.uid=s.template_uid
 WHERE s.namespace=$1 AND s.name=$2`
		if apply != "" {
			query += " FOR UPDATE OF s FOR SHARE OF t"
		}
		var raw, spec []byte
		if err := tx.QueryRowContext(ctx, query, namespace, name).Scan(&p.UID, &p.Version, &raw, &spec); err != nil {
			return err
		}
		var sb sandboxapi.Sandbox
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&sb); err != nil {
			return err
		}
		var tmpl templatespec.SandboxTemplateSpec
		if err := json.Unmarshal(spec, &tmpl); err != nil {
			return err
		}
		if err := templatespec.ValidateTemplateSpec(&tmpl); err != nil {
			return err
		}
		b := sb.Status.Volumes
		if sb.Name != name || sb.Namespace != namespace || string(sb.UID) != p.UID || !sb.DeletionTimestamp.IsZero() ||
			sb.Spec.HarnessStoreUID != "" || sb.Spec.WorkspaceVolumeUID != "" || b == nil || b.State == nil ||
			b.State.Layout != tmpl.StateVolume.Layout || (b.Workspace == nil) != (tmpl.WorkspaceVolume == nil) {
			return errors.New("expected an unmigrated Environment with complete template bindings")
		}
		state, err := inspect(ctx, objects, &sb, recordstore.HarnessStore, b.State.Name, b.State.UID, b.State.Layout)
		if err != nil {
			return err
		}
		p.Slots = append(p.Slots, state)
		sb.Spec.HarnessStoreUID = state.Volume.UID.String()
		if w := b.Workspace; w != nil {
			if w.Layout != tmpl.WorkspaceVolume.Layout {
				return errors.New("workspace layout mismatch")
			}
			workspace, err := inspect(ctx, objects, &sb, recordstore.Workspace, w.Name, w.UID, w.Layout)
			if err != nil {
				return err
			}
			p.Slots = append(p.Slots, workspace)
			sb.Spec.WorkspaceVolumeUID = workspace.Volume.UID.String()
		}
		data, err := json.Marshal(p)
		if err != nil {
			return err
		}
		digest = fmt.Sprintf("%x", sha256.Sum256(data))
		if apply == "" {
			return nil
		}
		if apply != digest {
			return errors.New("reviewed plan no longer matches; preview again")
		}
		for _, slot := range p.Slots {
			v, c := slot.Volume, slot.Claim
			if _, err := tx.ExecContext(ctx, `INSERT INTO environment_volume
 (uid,sandbox_uid,purpose,layout,filesystem,storage_class,capacity_bytes,provision_id)
 VALUES ($1,$2,$3,$4,$5,$6,$7,NULL)`, v.UID, p.UID, v.Purpose, v.Layout.Type, v.Layout.Filesystem, v.StorageClass, v.CapacityBytes); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO environment_volume_kubernetes_claim
 (volume_uid,namespace,name,claim_uid) VALUES ($1,$2,$3,$4)`, v.UID, c.Namespace, c.Name, c.UID); err != nil {
				return err
			}
		}
		sb.Generation++
		updated, err := json.Marshal(&sb)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sandbox_record SET object=$2,
 resource_version=GREATEST(nextval('sandbox_record_version'),resource_version+1) WHERE uid=$1`, p.UID, updated); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, recordstore.Channel, namespace+"/"+name)
	})
	return p, digest, err
}
