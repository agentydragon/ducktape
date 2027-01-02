package dispatcher

import (
	"fmt"
	"log/slog"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func DescribeSession(row *store.Session) (*dispatcherpb.Session, error) {
	_, known := dispatcherpb.SessionStatus_Materialization_name[int32(row.State)]
	if !known || row.State == dispatcherpb.SessionStatus_MATERIALIZATION_UNSPECIFIED {
		return nil, fmt.Errorf("unknown Session materialization %d", row.State)
	}
	result := &dispatcherpb.Session{
		SessionId: row.SessionID, PlacementGeneration: row.PlacementGeneration,
		Status:    &dispatcherpb.SessionStatus{Activity: describeActivity(row), Materialization: row.State, DeliveryBlocker: row.DeliveryBlocker, WakeAssessment: row.WakeAssessment},
		CreatedAt: timestamppb.New(row.CreatedAt), UpdatedAt: timestamppb.New(row.UpdatedAt),
		Options: proto.CloneOf(row.Options),
	}
	attachment := result.Status.Activity.GetObserved().GetEnvironmentHosted().GetHarness()
	switch attachment.GetState() {
	case harnesshostpb.HarnessAttachment_STATE_ATTACHED:
		result.Status.HarnessReady = proto.Bool(true)
	case harnesshostpb.HarnessAttachment_STATE_STARTING, harnesshostpb.HarnessAttachment_STATE_DETACHED:
		result.Status.HarnessReady = proto.Bool(false)
	}
	if row.ExecutionIdentity != nil {
		result.Identity = proto.CloneOf(row.ExecutionIdentity)
	}
	result.Status.Admission = dispatcherpb.SessionStatus_ADMISSION_OPEN
	if row.ClosedAt != nil {
		result.Status.Admission = dispatcherpb.SessionStatus_ADMISSION_CLOSED
	}
	result.Status.Archived = row.ArchivedAt != nil
	result.Status.HarnessStoreUid = row.Continuation.GetHarnessStoreUid()
	result.Status.RequiredEnvironment = dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_AVAILABLE
	if row.EnvironmentDeletedAt != nil {
		result.Status.RequiredEnvironment = dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_DELETED
		if row.Placement == placement.EnvironmentHosted {
			result.Status.Detached = true
			result.Status.AcceptsDetachedInput = row.RetainDetachedInput && row.ClosedAt == nil
			result.Status.HasNativeContinuation = row.Continuation.GetNativeSessionId() != "" && row.Continuation.GetHarnessStoreUid() != ""
			result.Status.HarnessReady = nil
			result.Status.Activity = &dispatcherpb.SessionActivity{
				RecordedAt: timestamppb.New(*row.EnvironmentDeletedAt),
				Kind: &dispatcherpb.SessionActivity_EnvironmentDown_{EnvironmentDown: &dispatcherpb.SessionActivity_EnvironmentDown{
					Cause: dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_DELETED,
				}},
			}
			result.Status.DeliveryBlocker = nil
			result.Status.WakeAssessment = nil
		}
	}
	if !row.Placement.MatchesSpec(row.Spec) {
		return nil, fmt.Errorf("stored Session placement disagrees with its spec")
	}
	result.Placement = proto.CloneOf(row.Spec.GetPlacement())
	if row.Reason != "" {
		result.Status.Reason = &row.Reason
	}
	return result, nil
}

func unknownActivity(row *store.Session, reason dispatcherpb.SessionActivity_Unknown_Reason) *dispatcherpb.SessionActivity {
	return &dispatcherpb.SessionActivity{
		RecordedAt: timestamppb.New(row.CreatedAt),
		Kind:       &dispatcherpb.SessionActivity_Unknown_{Unknown: &dispatcherpb.SessionActivity_Unknown{Reason: reason}},
	}
}

func describeActivity(row *store.Session) *dispatcherpb.SessionActivity {
	if row.Activity == nil {
		return unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_NOT_YET_OBSERVED)
	}
	activity := &dispatcherpb.SessionActivity{}
	if err := proto.Unmarshal(row.Activity, activity); err != nil {
		slog.Warn("decode stored Session activity", "session_id", row.SessionID, "error", err)
		return unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST)
	}
	// A newer writer can introduce a oneof variant this reader does not know.
	if activity.Kind == nil || activity.GetRecordedAt() == nil || activity.GetRecordedAt().CheckValid() != nil {
		return unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST)
	}
	if observed, ok := activity.Kind.(*dispatcherpb.SessionActivity_Observed); ok {
		owner := store.ActivityOwner{Central: row.Placement == placement.CentralSampler}
		if !row.ActivityLive || observed.Observed.GetSessionId() != row.SessionID || !owner.Matches(observed.Observed) {
			return unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST)
		}
	}
	if activity.GetEnvironmentDown() != nil && row.Placement == placement.CentralSampler {
		return unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST)
	}
	if down, ok := activity.Kind.(*dispatcherpb.SessionActivity_EnvironmentDown_); ok && down.EnvironmentDown.GetCause() == dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_SUSPENDED && !row.ActivityLive {
		return unknownActivity(row, dispatcherpb.SessionActivity_Unknown_REASON_STREAM_LOST)
	}
	return activity
}
