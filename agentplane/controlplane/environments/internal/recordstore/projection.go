package recordstore

import (
	"context"
	"database/sql"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func instant(v *metav1.Time) *time.Time {
	if v.IsZero() {
		return nil
	}
	return &v.Time
}

func nonemptyText(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func specFields(s *environmentapi.Environment) sqlcdb.ProjectSpecParams {
	spec := s.Spec
	fields := sqlcdb.ProjectSpecParams{
		EnvironmentUID: string(s.UID), CreatedAt: instant(&s.CreationTimestamp), DeleteRequestedAt: instant(s.DeletionTimestamp),
		SpecGeneration: s.Generation, Preset: s.Preset, DesiredRunning: spec.Running,
		WakeOnSend: spec.WakeOnSend, WakeGeneration: spec.WakeGeneration, ScopeRuntimeState: spec.ScopeRuntimeState,
		AllowServiceAccountResume: spec.ResumePolicy != nil && spec.ResumePolicy.AllowOwnServiceAccount,
		HarnessStoreUID:           nonemptyText(spec.HarnessStoreUID), WorkspaceVolumeUID: nonemptyText(spec.WorkspaceVolumeUID),
	}
	if spec.Identity != nil {
		fields.ClaimID = nonemptyText(spec.Identity.ClaimID)
	}
	if d := spec.IdleSuspendAfter; d != nil {
		fields.IdleSuspendAfterNs = sql.NullInt64{Int64: d.Nanoseconds(), Valid: true}
	}
	return fields
}

// The parent row stays locked through the spec and dependent inserts.
func projectChildren(ctx context.Context, q *sqlcdb.Queries, s *environmentapi.Environment) error {
	uid, status := string(s.UID), s.Status
	l := sqlcdb.ProjectLifecycleParams{
		EnvironmentUID: uid, IdleSuspendAt: instant(status.IdleSuspendAt), QuiescedIncarnationUID: status.QuiescedIncarnation,
		StopAcknowledged: status.SuspendedBy != nil && *status.SuspendedBy == observedstate.SuspendedByRequested,
		Quiescing:        status.StopStage == observedstate.StopStageQuiescing, TeardownStarted: status.StopStage == observedstate.StopStageDeleting,
		StoppedConfirmed:       status.StopStage == observedstate.StopStageStopped,
		DeletionSessionsSealed: meta.IsStatusConditionTrue(status.Conditions, environmentapi.ConditionQuiesced),
		OperatingMode:          nonemptyText(string(status.OperatingMode)),
	}
	if by := status.SuspendedBy; by != nil {
		l.SuspendedBy = new(string(*by))
	}
	if g := status.SuspendedAtWakeGeneration; g != nil {
		l.IdleHoldGeneration = sql.NullInt64{Int64: *g, Valid: true}
	}
	if i := status.Incarnation; i != nil {
		l.IncarnationName, l.IncarnationUID = &i.Name, &i.UID
	}
	if a := status.QuiesceAttempt; a != nil {
		l.QuiesceTargetUID, l.QuiesceAttemptedAt = &a.RunnerPodUID, &a.AttemptedAt.Time
	}
	if err := q.ProjectLifecycle(ctx, l); err != nil {
		return err
	}
	if c := status.RunnerCredential; c != nil {
		if err := q.ProjectRunnerCredential(ctx, sqlcdb.ProjectRunnerCredentialParams{
			EnvironmentUID: uid, PodUID: nonemptyText(c.PodUID), LastVmiUID: nonemptyText(c.LastVMIUID), IsVm: c.Kind == environmentapi.RunnerCredentialKindVM,
		}); err != nil {
			return err
		}
	}
	for i, b := range status.IdleSuspendBlockers {
		if err := q.ProjectIdleBlocker(ctx, sqlcdb.ProjectIdleBlockerParams{
			EnvironmentUID: uid, Position: sql.NullInt16{Int16: int16(i), Valid: true}, Reason: string(b.Reason), SessionID: b.SessionID,
		}); err != nil {
			return err
		}
	}
	for i, c := range status.Conditions {
		if err := q.ProjectCondition(ctx, sqlcdb.ProjectConditionParams{
			EnvironmentUID: uid, Position: int16(i), Type: c.Type, Status: string(c.Status), ObservedGeneration: c.ObservedGeneration,
			LastTransitionTime: c.LastTransitionTime.Rfc3339Copy().Time, Reason: c.Reason, Message: c.Message,
		}); err != nil {
			return err
		}
	}
	return projectVolumeBindings(ctx, q, uid, status.Volumes)
}

func projectVolumeBindings(ctx context.Context, q *sqlcdb.Queries, uid string, volumes *environmentapi.EnvironmentVolumes) error {
	if volumes == nil {
		return nil
	}
	bind := func(purpose volumepb.VolumePurpose, name, claimUID string, layout environmentapi.VolumeLayout) error {
		stored, err := storedPurpose(purpose)
		if err != nil {
			return err
		}
		return q.ProjectVolumeBinding(ctx, sqlcdb.ProjectVolumeBindingParams{
			EnvironmentUID: uid, Purpose: stored, ClaimName: name, ClaimUID: claimUID, Layout: string(layout.Type), Filesystem: layout.Filesystem,
		})
	}
	if b := volumes.State; b != nil {
		if err := bind(volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, b.Name, b.UID, b.Layout); err != nil {
			return err
		}
	}
	if b := volumes.Workspace; b != nil {
		return bind(volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, b.Name, b.UID, b.Layout)
	}
	return nil
}
