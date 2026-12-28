package recordstore

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	detailspb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/details"
	legacy "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/legacy"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// ReplaceFields replaces a locked parent’s spec and all dependent rows in the
// same transaction. The creation receipt and Runtime assignment belong to the
// parent itself and survive the cascade.
func ReplaceFields(ctx context.Context, tx *sql.Tx, s *environmentapi.Environment) error {
	q := sqlcdb.New(tx)
	if err := q.ClearEnvironmentFields(ctx, string(s.UID)); err != nil {
		return err
	}
	return projectCurrent(ctx, q, s)
}

func projectCurrent(ctx context.Context, q *sqlcdb.Queries, s *environmentapi.Environment) error {
	if err := q.ProjectSpec(ctx, specFields(s)); err != nil {
		return err
	}
	if err := projectChildren(ctx, q, s); err != nil {
		return err
	}
	return projectDetails(ctx, q, s)
}

func projectDetails(ctx context.Context, q *sqlcdb.Queries, s *environmentapi.Environment) error {
	// The existing details column stores labels and annotations in Kubernetes
	// protobuf format. Keep the codec at the storage boundary for rolling upgrades.
	m := metav1.ObjectMeta{Labels: s.Labels, Annotations: s.Annotations}
	data, err := m.Marshal()
	if err != nil {
		return err
	}
	spec, status := s.Spec, s.Status
	d := &detailspb.RecordDetails{
		ObjectMetaProto: data, HasResumePolicy: spec.ResumePolicy != nil,
		InboxTags: spec.InboxTags, HarnessStoreUid: spec.HarnessStoreUID, WorkspaceVolumeUid: spec.WorkspaceVolumeUID,
		OperatingMode: string(status.OperatingMode), SuspendedByIdle: status.SuspendedBy != nil && *status.SuspendedBy == observedstate.SuspendedByIdle,
	}
	if a := spec.Attachments; a != nil {
		d.Attachments = &detailspb.Attachments{WorkspaceVolumeUid: a.WorkspaceVolumeUID, HarnessStoreUid: a.HarnessStoreUID}
	}
	if spec.Identity != nil {
		d.IdentityName = &spec.Identity.Name
	}
	for i := range status.Conditions {
		data, err := status.Conditions[i].Marshal()
		if err != nil {
			return err
		}
		d.ConditionProto = append(d.ConditionProto, data)
	}
	for _, b := range status.IdleSuspendBlockers {
		d.IdleBlockers = append(d.IdleBlockers, &detailspb.Blocker{Reason: string(b.Reason), SessionId: b.SessionID})
	}
	if v := status.Volumes; v != nil {
		d.Volumes = &detailspb.Volumes{}
		if c := v.State; c != nil {
			d.Volumes.State = claim(c.Name, c.UID, c.Layout)
		}
		if c := v.Workspace; c != nil {
			d.Volumes.Workspace = claim(c.Name, c.UID, c.Layout)
		}
		if c := v.Runtime; c != nil {
			d.Volumes.Runtime = claim(c.Name, c.UID, c.Layout)
		}
	}
	raw, err := proto.Marshal(d)
	if err != nil {
		return err
	}
	return q.ProjectDetails(ctx, string(s.UID), raw)
}

func claim(name, uid string, layout templatespec.VolumeLayout) *detailspb.Claim {
	return &detailspb.Claim{Name: name, Uid: uid, Layout: string(layout.Type), Filesystem: layout.Filesystem}
}

func claimLayout(c *detailspb.Claim) templatespec.VolumeLayout {
	return templatespec.VolumeLayout{Type: templatespec.VolumeLayoutType(c.Layout), Filesystem: c.Filesystem}
}

func timestamp(t *time.Time) *metav1.Time {
	if t == nil {
		return nil
	}
	v := metav1.NewTime(*t).Rfc3339Copy()
	return &v
}

func typedEnvironment(row sqlcdb.ReadEnvironmentsRow) (*environmentapi.Environment, error) {
	if row.DetailsProto == nil || !row.SpecGeneration.Valid || !row.StopAcknowledged.Valid {
		return nil, fmt.Errorf("environment %s has incomplete projections", row.UID)
	}
	var d detailspb.RecordDetails
	if err := proto.Unmarshal(row.DetailsProto, &d); err != nil {
		return nil, err
	}
	var s environmentapi.Environment
	var metadata metav1.ObjectMeta
	if err := metadata.Unmarshal(d.ObjectMetaProto); err != nil {
		return nil, err
	}
	s.Labels, s.Annotations = metadata.Labels, metadata.Annotations
	s.UID, s.Name, s.Namespace = types.UID(row.UID), row.Name, row.Namespace
	s.Revision, s.Generation = row.ResourceVersion, row.SpecGeneration.Int64
	if t := timestamp(row.CreatedAt); t != nil {
		s.CreationTimestamp = *t
	}
	s.DeletionTimestamp = timestamp(row.DeleteRequestedAt)
	s.Preset = row.Preset
	s.Spec = environmentapi.EnvironmentSpec{
		Template: optionalText(row.TemplateName), TemplateUID: row.TemplateUID,
		Running: row.DesiredRunning.Bool, WakeOnSend: row.WakeOnSend.Bool,
		WakeGeneration: row.WakeGeneration.Int64, ScopeRuntimeState: row.ScopeRuntimeState.Bool,
		InboxTags:       d.InboxTags,
		HarnessStoreUID: d.HarnessStoreUid, WorkspaceVolumeUID: d.WorkspaceVolumeUid,
	}
	if a := d.Attachments; a != nil {
		if a.WorkspaceVolumeUid == "" || d.WorkspaceVolumeUid != "" || d.HarnessStoreUid != "" {
			return nil, fmt.Errorf("invalid volume attachments for Environment %s", row.UID)
		}
		s.Spec.Attachments = &environmentapi.VolumeAttachments{WorkspaceVolumeUID: a.WorkspaceVolumeUid, HarnessStoreUID: a.HarnessStoreUid}
	}
	if row.IdleSuspendAfterNs.Valid {
		s.Spec.IdleSuspendAfter = &metav1.Duration{Duration: time.Duration(row.IdleSuspendAfterNs.Int64)}
	}
	if d.HasResumePolicy {
		s.Spec.ResumePolicy = &environmentapi.ResumePolicy{AllowOwnServiceAccount: row.AllowServiceAccountResume.Bool}
	}
	if d.IdentityName != nil {
		ref := &environmentapi.IdentityRef{Name: *d.IdentityName, ClaimID: optionalText(row.ClaimID)}
		if ref.Name == row.ActingIdentityName {
			ref.UID = row.ActingIdentityUID
		}
		s.Spec.Identity = ref
	}
	st := &s.Status
	st.OperatingMode = environmentapi.OperatingMode(d.OperatingMode)
	st.IdleSuspendAt = timestamp(row.IdleSuspendAt)
	st.QuiescedIncarnation = row.QuiescedIncarnationUID
	if row.IdleHoldGeneration.Valid {
		st.SuspendedAtWakeGeneration = &row.IdleHoldGeneration.Int64
	}
	if row.IncarnationName != nil {
		st.Incarnation = &environmentapi.Incarnation{Name: *row.IncarnationName, UID: *row.CurrentUID}
	}
	if row.QuiesceTargetUID != nil {
		st.QuiesceAttempt = &environmentapi.QuiesceAttempt{RunnerPodUID: *row.QuiesceTargetUID, AttemptedAt: *timestamp(row.QuiesceAttemptedAt)}
	}
	switch {
	case row.StopAcknowledged.Bool:
		by := observedstate.SuspendedByRequested
		st.SuspendedBy = &by
	case d.SuspendedByIdle:
		by := observedstate.SuspendedByIdle
		st.SuspendedBy = &by
	}
	switch {
	case row.Quiescing.Bool:
		st.StopStage = observedstate.StopStageQuiescing
	case row.TeardownStarted.Bool:
		st.StopStage = observedstate.StopStageDeleting
	case row.StoppedConfirmed.Bool:
		st.StopStage = observedstate.StopStageStopped
	}
	if row.IsVm.Valid {
		kind := environmentapi.RunnerCredentialKindPod
		if row.IsVm.Bool {
			kind = environmentapi.RunnerCredentialKindVM
		}
		st.RunnerCredential = &environmentapi.RunnerCredential{Kind: kind, PodUID: optionalText(row.PodUID), LastVMIUID: optionalText(row.LastVmiUID)}
	}
	for _, data := range d.ConditionProto {
		var c metav1.Condition
		if err := c.Unmarshal(data); err != nil {
			return nil, err
		}
		st.Conditions = append(st.Conditions, c)
	}
	for _, b := range d.IdleBlockers {
		st.IdleSuspendBlockers = append(st.IdleSuspendBlockers, environmentapi.AutosuspendBlocker{Reason: environmentapi.AutosuspendBlockerReason(b.Reason), SessionID: b.SessionId})
	}
	if v := d.Volumes; v != nil {
		st.Volumes = &environmentapi.EnvironmentVolumes{}
		if c := v.State; c != nil {
			st.Volumes.State = &environmentapi.StateBinding{Name: c.Name, UID: c.Uid, Layout: claimLayout(c)}
		}
		if c := v.Workspace; c != nil {
			st.Volumes.Workspace = &environmentapi.WorkspaceBinding{Name: c.Name, UID: c.Uid, Layout: claimLayout(c)}
		}
		if c := v.Runtime; c != nil {
			st.Volumes.Runtime = &environmentapi.StateBinding{Name: c.Name, UID: c.Uid, Layout: claimLayout(c)}
		}
	}
	return &s, nil
}

// Verify that every reconstructed record matches what the old reader served
// before committing the small live inventory.
func backfillDetails(ctx context.Context, tx *sql.Tx) error {
	return checkInventory(ctx, tx, true)
}

// Recheck the committed projections, without repairing them, before allowing
// the first typed-only writer. An incomplete inventory must stop the rollout.
func verifyDetails(ctx context.Context, tx *sql.Tx) error {
	return checkInventory(ctx, tx, false)
}

func checkInventory(ctx context.Context, tx *sql.Tx, backfill bool) error {
	q := sqlcdb.New(tx)
	rows, err := legacy.New(tx).LockEnvironmentInventory(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var old environmentapi.Environment
		if err := decodeLegacyEnvironment(row.Object, &old); err != nil {
			return err
		}
		if string(old.UID) != row.UID {
			return fmt.Errorf("environment %s: inconsistent UID", row.UID)
		}
		if backfill {
			if err := projectDetails(ctx, q, &old); err != nil {
				return err
			}
		}
		current, err := readEnvironment(ctx, q, types.NamespacedName{Namespace: old.Namespace, Name: old.Name})
		if err != nil {
			return err
		}
		old.Status.RuntimeAssignment = current.Status.RuntimeAssignment
		if old.Spec.Identity != nil && current.Spec.Identity != nil {
			old.Spec.Identity.UID = current.Spec.Identity.UID
		}
		same, err := sameRecord(&old, current)
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("environment %s: typed record differs from object", row.UID)
		}
	}
	return nil
}
