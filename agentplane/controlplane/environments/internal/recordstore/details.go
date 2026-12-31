package recordstore

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	detailspb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/details"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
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
		TypedColumns: true, ObjectMetaProto: data, HasResumePolicy: spec.ResumePolicy != nil,
		HarnessStoreUid: spec.HarnessStoreUID, WorkspaceVolumeUid: spec.WorkspaceVolumeUID,
		OperatingMode: string(status.OperatingMode), SuspendedByIdle: status.SuspendedBy != nil && *status.SuspendedBy == observedstate.SuspendedByIdle,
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
	}
	raw, err := proto.Marshal(d)
	if err != nil {
		return err
	}
	return q.ProjectDetails(ctx, string(s.UID), raw)
}

func claim(name, uid string, layout environmentapi.VolumeLayout) *detailspb.Claim {
	return &detailspb.Claim{Name: name, Uid: uid, Layout: string(layout.Type), Filesystem: layout.Filesystem}
}

func claimLayout(c *detailspb.Claim) environmentapi.VolumeLayout {
	return environmentapi.VolumeLayout{Type: environmentapi.VolumeLayoutType(c.Layout), Filesystem: c.Filesystem}
}

func timestamp(t *time.Time) *metav1.Time {
	if t == nil {
		return nil
	}
	v := metav1.NewTime(*t).Rfc3339Copy()
	return &v
}

// children are an Environment's rows in the condition and idle blocker tables, in their recorded order.
type children struct {
	conditions []sqlcdb.ReadConditionsRow
	blockers   []sqlcdb.ReadIdleBlockersRow
}

func typedEnvironment(row sqlcdb.ReadEnvironmentsRow, rows children) (*environmentapi.Environment, error) {
	if !row.SpecGeneration.Valid || !row.Quiescing.Valid {
		return nil, fmt.Errorf("environment %s has incomplete projections", row.UID)
	}
	var s environmentapi.Environment
	var d *detailspb.RecordDetails
	if row.DetailsProto != nil {
		d = &detailspb.RecordDetails{}
		if err := proto.Unmarshal(row.DetailsProto, d); err != nil {
			return nil, err
		}
		var metadata metav1.ObjectMeta
		if err := metadata.Unmarshal(d.ObjectMetaProto); err != nil {
			return nil, err
		}
		s.Labels, s.Annotations = metadata.Labels, metadata.Annotations
	}
	s.UID, s.Name, s.Namespace = types.UID(row.UID), row.Name, row.Namespace
	s.Revision, s.Generation = row.ResourceVersion, row.SpecGeneration.Int64
	if t := timestamp(row.CreatedAt); t != nil {
		s.CreationTimestamp = *t
	}
	s.DeletionTimestamp = timestamp(row.DeleteRequestedAt)
	s.Preset = row.Preset
	s.Spec = environmentapi.EnvironmentSpec{
		Running: row.DesiredRunning.Bool, WakeOnSend: row.WakeOnSend.Bool,
		WakeGeneration: row.WakeGeneration.Int64, ScopeRuntimeState: row.ScopeRuntimeState.Bool,
	}
	if row.BackendProto != nil {
		var spec environmentpb.EnvironmentSpec
		if err := proto.Unmarshal(row.BackendProto, &spec); err != nil {
			return nil, err
		}
		backend, err := environmentapi.ParseBackend(&spec)
		if err != nil {
			return nil, fmt.Errorf("environment %s: %w", row.UID, err)
		}
		s.Spec.Backend = backend
	}
	if row.IdleSuspendAfterNs.Valid {
		s.Spec.IdleSuspendAfter = &metav1.Duration{Duration: time.Duration(row.IdleSuspendAfterNs.Int64)}
	}
	if row.ActingIdentityUID != "" {
		s.Spec.Identity = &environmentapi.IdentityRef{UID: row.ActingIdentityUID, ClaimID: optionalText(row.ClaimID)}
	}
	st := &s.Status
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
	if d != nil && !d.TypedColumns {
		return &s, detailFields(&s, d, row)
	}
	return &s, columnFields(&s, row, rows)
}

// columnFields reads the fields that the details proto held from their own columns and rows.
func columnFields(s *environmentapi.Environment, row sqlcdb.ReadEnvironmentsRow, rows children) error {
	s.Spec.HarnessStoreUID, s.Spec.WorkspaceVolumeUID = optionalText(row.HarnessStoreUID), optionalText(row.WorkspaceVolumeUID)
	if row.AllowServiceAccountResume.Bool {
		s.Spec.ResumePolicy = &environmentapi.ResumePolicy{AllowOwnServiceAccount: true}
	}
	st := &s.Status
	st.OperatingMode = environmentapi.OperatingMode(optionalText(row.OperatingMode))
	if row.SuspendedBy != nil {
		st.SuspendedBy = new(observedstate.SuspendedBy(*row.SuspendedBy))
	}
	for _, c := range rows.conditions {
		st.Conditions = append(st.Conditions, metav1.Condition{
			Type: c.Type, Status: metav1.ConditionStatus(c.Status), ObservedGeneration: c.ObservedGeneration,
			LastTransitionTime: *timestamp(&c.LastTransitionTime), Reason: c.Reason, Message: c.Message,
		})
	}
	for _, b := range rows.blockers {
		st.IdleSuspendBlockers = append(st.IdleSuspendBlockers, environmentapi.AutosuspendBlocker{Reason: environmentapi.AutosuspendBlockerReason(b.Reason), SessionID: b.SessionID})
	}
	layout := func(layout, filesystem *string) environmentapi.VolumeLayout {
		return environmentapi.VolumeLayout{Type: environmentapi.VolumeLayoutType(*layout), Filesystem: *filesystem}
	}
	if row.StateClaimName != nil || row.WorkspaceClaimName != nil {
		st.Volumes = &environmentapi.EnvironmentVolumes{}
	}
	if row.StateClaimName != nil {
		st.Volumes.State = &environmentapi.StateBinding{Name: *row.StateClaimName, UID: *row.StateClaimUID, Layout: layout(row.StateLayout, row.StateFilesystem)}
	}
	if row.WorkspaceClaimName != nil {
		st.Volumes.Workspace = &environmentapi.WorkspaceBinding{Name: *row.WorkspaceClaimName, UID: *row.WorkspaceClaimUID, Layout: layout(row.WorkspaceLayout, row.WorkspaceFilesystem)}
	}
	return nil
}

// detailFields reads those fields from a details proto that a writer without the columns wrote.
// CLEANUP(added 2026-12-31): Remove with the migration that converts every such row to the columns
// (task DAG ENVIRONMENT_DETAILS_COLUMNS).
func detailFields(s *environmentapi.Environment, d *detailspb.RecordDetails, row sqlcdb.ReadEnvironmentsRow) error {
	s.Spec.HarnessStoreUID, s.Spec.WorkspaceVolumeUID = d.HarnessStoreUid, d.WorkspaceVolumeUid
	if d.HasResumePolicy {
		s.Spec.ResumePolicy = &environmentapi.ResumePolicy{AllowOwnServiceAccount: row.AllowServiceAccountResume.Bool}
	}
	st := &s.Status
	st.OperatingMode = environmentapi.OperatingMode(d.OperatingMode)
	switch {
	case row.StopAcknowledged.Bool:
		by := observedstate.SuspendedByRequested
		st.SuspendedBy = &by
	case d.SuspendedByIdle:
		by := observedstate.SuspendedByIdle
		st.SuspendedBy = &by
	}
	for _, data := range d.ConditionProto {
		var c metav1.Condition
		if err := c.Unmarshal(data); err != nil {
			return err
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
	}
	return nil
}
