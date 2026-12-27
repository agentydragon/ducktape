package recordstore

import (
	"context"
	"database/sql"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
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

// projectEnvironment is the historical object backfill used by Goose 21-23.
func projectEnvironment(ctx context.Context, q *sqlcdb.Queries, s *sandboxapi.Sandbox) error {
	if err := q.ProjectLegacySpec(ctx, specFields(s)); err != nil {
		return err
	}
	return projectChildren(ctx, q, s)
}

func specFields(s *sandboxapi.Sandbox) sqlcdb.ProjectSpecParams {
	spec := s.Spec
	fields := sqlcdb.ProjectSpecParams{
		EnvironmentUID: string(s.UID), CreatedAt: instant(&s.CreationTimestamp), DeleteRequestedAt: instant(s.DeletionTimestamp),
		SpecGeneration: s.Generation, TemplateName: spec.Template, DesiredRunning: spec.Running,
		WakeOnSend: spec.WakeOnSend, WakeGeneration: spec.WakeGeneration, ScopeRuntimeState: spec.ScopeRuntimeState,
		AllowServiceAccountResume: spec.ResumePolicy != nil && spec.ResumePolicy.AllowOwnServiceAccount,
	}
	if preset, ok := s.Labels["agentplane.allegedly.works/preset"]; ok {
		fields.Preset = &preset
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
func projectChildren(ctx context.Context, q *sqlcdb.Queries, s *sandboxapi.Sandbox) error {
	uid := string(s.UID)
	spec, status := s.Spec, s.Status
	for _, tag := range spec.InboxTags {
		if err := q.ProjectInboxTag(ctx, uid, []byte(tag)); err != nil {
			return err
		}
	}
	l := sqlcdb.ProjectLifecycleParams{
		EnvironmentUID: uid, IdleSuspendAt: instant(status.IdleSuspendAt), QuiescedIncarnationUID: status.QuiescedIncarnation,
		StopAcknowledged: status.SuspendedBy != nil && *status.SuspendedBy == observedstate.SuspendedByRequested,
		Quiescing:        status.StopStage == observedstate.StopStageQuiescing, TeardownStarted: status.StopStage == observedstate.StopStageDeleting,
		StoppedConfirmed:       status.StopStage == observedstate.StopStageStopped,
		DeletionSessionsSealed: meta.IsStatusConditionTrue(status.Conditions, sandboxapi.ConditionQuiesced),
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
			EnvironmentUID: uid, PodUID: nonemptyText(c.PodUID), LastVmiUID: nonemptyText(c.LastVMIUID), IsVm: c.Kind == sandboxapi.RunnerCredentialKindVM,
		}); err != nil {
			return err
		}
	}
	if f := status.FirecrackerSuspension; f != nil {
		if err := q.ProjectFirecrackerSuspend(ctx, sqlcdb.ProjectFirecrackerSuspendParams{
			EnvironmentUID: uid, Generation: f.Generation, IdleSince: f.IdleSince.Time, Step: sqlcdb.FirecrackerSuspendStep(f.Phase),
		}); err != nil {
			return err
		}
	}
	for _, b := range status.IdleSuspendBlockers {
		if err := q.ProjectIdleBlocker(ctx, uid, string(b.Reason), b.SessionID); err != nil {
			return err
		}
	}
	if volumes := status.Volumes; volumes != nil {
		pin := func(purpose, name, id string, layout templatespec.VolumeLayout) error {
			return q.ProjectOwnedClaim(ctx, sqlcdb.ProjectOwnedClaimParams{EnvironmentUID: uid, Purpose: purpose, ClaimName: name, ClaimUID: id, Layout: string(layout.Type), Filesystem: layout.Filesystem})
		}
		if c := volumes.State; c != nil && spec.HarnessStoreUID == "" {
			if err := pin("State", c.Name, c.UID, c.Layout); err != nil {
				return err
			}
		}
		if c := volumes.Workspace; c != nil && spec.WorkspaceVolumeUID == "" {
			if err := pin("Workspace", c.Name, c.UID, c.Layout); err != nil {
				return err
			}
		}
		if c := volumes.Runtime; c != nil {
			if err := pin("Runtime", c.Name, c.UID, c.Layout); err != nil {
				return err
			}
		}
	}
	return nil
}
