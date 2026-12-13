package orchestrationv1

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/dispatchstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// summaryBatch is the most Sessions one BatchGetSessionSummaries reads.
const summaryBatch = 200

// SessionListing is a Session as its history records it, in the fields a listing of a Sandbox's Sessions shows: none
// of its instructions, working directory or transcript.
type SessionListing struct {
	SessionID string `json:"session_id"`
	// Runner is absent until a runner has attached the Session.
	Runner *RunnerSnapshot `json:"runner,omitempty"`
	// FeedStatus is FEED_STATUS_UNSPECIFIED until a runner attachment is observed.
	FeedStatus     string     `json:"feed_status"`
	FeedError      *string    `json:"feed_error,omitempty"`
	IdleSince      *time.Time `json:"idle_since,omitempty"`
	LastTurnStatus *string    `json:"last_turn_status,omitempty"`
	FirstEventAt   *time.Time `json:"first_event_at,omitempty"`
	LastEventAt    *time.Time `json:"last_event_at,omitempty"`
}

// RunnerSnapshot is the runner's last report of the Session.
type RunnerSnapshot struct {
	Harness       string `json:"harness"`
	HarnessState  string `json:"harness_state"`
	LaunchOutcome string `json:"launch_outcome"`
	// ActiveTurnID is absent while no turn runs.
	ActiveTurnID *string `json:"active_turn_id,omitempty"`
}

// SessionState is the result of get_session.
type SessionState struct {
	SandboxReady Readiness `json:"sandbox_ready"`
	// Status is absent for a Session not created through the Session Dispatcher.
	Status *SessionMaterialization `json:"status,omitempty"`
	// Session is absent until the Session's runner has written it.
	Session    *SessionListing   `json:"session,omitempty"`
	Dispatches []CommandDelivery `json:"dispatches"`
}

// Readiness is a Sandbox's readiness as EnvironmentService reports it.
type Readiness struct {
	// Status is True when the Sandbox is ready and False otherwise, a Ready condition's vocabulary.
	Status  metav1.ConditionStatus `json:"status"`
	Reason  string                 `json:"reason"`
	Message string                 `json:"message,omitempty"`
}

// SessionMaterialization is the Dispatcher's durable owner admission, separate from command delivery.
type SessionMaterialization struct {
	Materialization string    `json:"materialization"`
	Reason          *string   `json:"reason,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Delivery is where the Session Dispatcher has one of a Session's commands.
type Delivery struct {
	State     string    `json:"state"`
	Reason    *string   `json:"reason,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// CommandDelivery is where the Session Dispatcher has one of a Session's commands.
type CommandDelivery struct {
	CommandID string          `json:"command_id"`
	Operation string          `json:"operation"`
	History   *CommandHistory `json:"history,omitempty"`
	Delivery
}

// CommandHistory is the latest observed effect for a command, independently of Dispatcher admission.
type CommandHistory struct {
	Outcome string  `json:"outcome"`
	TurnID  *string `json:"turn_id,omitempty"`
	Reason  *string `json:"reason,omitempty"`
}

// SessionList is the result of list_sessions.
type SessionList struct {
	Sessions []SessionListing `json:"sessions"`
}

// getSession reads a Session of the named incarnation from EnvironmentService, the Session Dispatcher and the History
// Service. A Session that neither its session nor its history ties to that incarnation is refused as not found, so a
// grant on one Sandbox reads no other's Sessions.
func (e *Executor) getSession(ctx context.Context, backend backendClients, args contract.SessionTarget) (SessionState, error) {
	ctx, cancel, err := e.sessionReadContext(ctx)
	if err != nil {
		return SessionState{}, err
	}
	defer cancel()
	environment, session, summary, err := e.sessionForRead(ctx, backend, args.Sandbox, args.SessionID.String())
	if err != nil {
		return SessionState{}, err
	}
	listed, err := backend.dispatcher.ListDispatches(ctx, &dispatcherpb.ListDispatchesRequest{
		Filter: &dispatcherpb.DispatchFilter{Scope: &dispatcherpb.DispatchFilter_SessionId{SessionId: args.SessionID.String()}},
	})
	if err != nil {
		return SessionState{}, readError("Session Dispatcher", err)
	}
	dispatches := listed.GetDispatches()
	recent := dispatches[max(0, len(dispatches)-contract.RecentDispatches):]
	var history map[string]*CommandHistory
	if summary != nil && len(recent) > 0 {
		history, err = e.commandHistory(ctx, backend, args.SessionID.String(), summary.GetCommittedCursor(), recent)
		if err != nil {
			return SessionState{}, err
		}
	}
	readiness := environment.GetObservedState().GetReadiness()
	state := SessionState{
		SandboxReady: Readiness{Status: metav1.ConditionFalse, Reason: readiness.GetReason(), Message: readiness.GetDetail()},
		Dispatches:   make([]CommandDelivery, 0, len(recent)),
	}
	if readiness.GetState() == environmentpb.ReadinessState_READINESS_STATE_READY {
		state.SandboxReady.Status = metav1.ConditionTrue
	}
	if o := session.GetSession(); o != nil {
		if o.GetStatus() == nil {
			return SessionState{}, readError("Session Dispatcher", errors.New("Session status is missing"))
		}
		state.Status = &SessionMaterialization{
			Materialization: o.GetStatus().GetMaterialization().String(), Reason: o.GetStatus().Reason,
			CreatedAt: o.GetCreatedAt().AsTime(), UpdatedAt: o.GetUpdatedAt().AsTime(),
		}
	}
	if summary != nil {
		state.Session = new(listing(summary))
	}
	for _, dispatch := range slices.Backward(recent) {
		state.Dispatches = append(state.Dispatches, CommandDelivery{
			CommandID: dispatch.GetCommandId(), Operation: dispatch.GetOperation().String(), History: history[dispatch.GetCommandId()],
			Delivery: Delivery{
				State: dispatchstate.NormalizeDeliveryState(dispatch.GetState()).String(), Reason: dispatch.Reason,
				CreatedAt: dispatch.GetCreatedAt().AsTime(), UpdatedAt: dispatch.GetUpdatedAt().AsTime(),
			},
		})
	}
	return state, nil
}

// commandHistory starts before every listed admission. Clamp to the known committed prefix because
// the Dispatcher may acknowledge a runner admission before History has ingested it. Without an
// admission cursor, only a read from zero covers any outcome already recorded for that command.
func (e *Executor) commandHistory(ctx context.Context, backend backendClients, sessionID string, committed uint64, dispatches []*dispatcherpb.Dispatch) (map[string]*CommandHistory, error) {
	after := committed
	result := make(map[string]*CommandHistory, len(dispatches))
	for _, dispatch := range dispatches {
		result[dispatch.GetCommandId()] = nil
		if cursor := dispatch.GetAdmission().GetCursor(); cursor > 0 {
			after = min(after, cursor-1)
		} else {
			after = 0
		}
	}
	stream, err := backend.history.FollowSession(ctx, &historypb.FollowSessionRequest{
		SessionId: sessionID,
		Start:     &historypb.FollowSessionRequest_AfterCursor{AfterCursor: after},
		Kinds: []historypb.EventKind{
			historypb.EventKind_EVENT_KIND_HARNESS_USER_MESSAGE_CONFIRMED,
			historypb.EventKind_EVENT_KIND_MODEL_CHANGED,
			historypb.EventKind_EVENT_KIND_REASONING_EFFORT_CHANGED,
			historypb.EventKind_EVENT_KIND_COMMAND_FAILED,
			historypb.EventKind_EVENT_KIND_COMMAND_NOOP,
		},
	})
	if err != nil {
		return nil, readError("History Service", err)
	}
	record := func(commandID string, fact *CommandHistory) {
		if _, listed := result[commandID]; listed {
			result[commandID] = fact
		}
	}
	for {
		frame, err := stream.Recv()
		if err != nil {
			return nil, readError("History Service", err)
		}
		for _, entry := range frame.GetEntries().GetEntries() {
			switch observation := entry.GetEvent().GetObservation().(type) {
			case *eventpb.Event_HarnessUserMessageConfirmed:
				confirmed := observation.HarnessUserMessageConfirmed
				for _, id := range confirmed.GetOriginCommandIds() {
					record(id, &CommandHistory{Outcome: "confirmed", TurnID: new(confirmed.GetTurnId())})
				}
			case *eventpb.Event_ModelChanged:
				record(observation.ModelChanged.GetCommandId(), &CommandHistory{Outcome: "applied"})
			case *eventpb.Event_ReasoningEffortChanged:
				record(observation.ReasoningEffortChanged.GetCommandId(), &CommandHistory{Outcome: "applied"})
			case *eventpb.Event_CommandFailed:
				record(observation.CommandFailed.GetCommandId(), &CommandHistory{Outcome: "failed", Reason: new(observation.CommandFailed.GetReason())})
			case *eventpb.Event_CommandNoop:
				record(observation.CommandNoop.GetCommandId(), &CommandHistory{Outcome: "no_op", Reason: new(observation.CommandNoop.GetReason())})
			}
		}
		switch frame.GetFrame().(type) {
		case *historypb.FollowSessionResponse_CaughtUp:
			return result, nil
		case *historypb.FollowSessionResponse_ReconnectRequired:
			return nil, readError("History Service", status.Error(codes.Unavailable, "History read requires reconnect"))
		case *historypb.FollowSessionResponse_Removed:
			return nil, readError("History Service", status.Error(codes.DataLoss, "command history contains a removed range"))
		}
	}
}

// listSessions reads the Sessions the History Service records for the named incarnation, which it finds by UID alone:
// a Sandbox deleted since keeps its Sessions there.
func (e *Executor) listSessions(ctx context.Context, backend backendClients, args contract.ListSessionsArgs) (SessionList, error) {
	found, err := backend.history.FindSessions(ctx, &historypb.FindSessionsRequest{
		Sandbox: &historypb.FindSessionsRequest_SandboxUid{SandboxUid: string(args.Sandbox.UID)},
	})
	if err != nil {
		return SessionList{}, readError("History Service", err)
	}
	ids := make([]string, 0, len(found.GetSessions()))
	for _, session := range found.GetSessions() {
		ids = append(ids, session.GetSessionId())
	}
	list := SessionList{Sessions: make([]SessionListing, 0, len(ids))}
	for batch := range slices.Chunk(ids, summaryBatch) {
		read, err := backend.history.BatchGetSessionSummaries(ctx, &historypb.BatchGetSessionSummariesRequest{SessionIds: batch})
		if err != nil {
			return SessionList{}, readError("History Service", err)
		}
		for _, summary := range read.GetSummaries() {
			list.Sessions = append(list.Sessions, listing(summary))
		}
	}
	// Newest first by first event, a Session with none folded yet ahead of the rest.
	slices.SortFunc(list.Sessions, func(a, b SessionListing) int {
		switch {
		case a.FirstEventAt == nil && b.FirstEventAt != nil:
			return -1
		case a.FirstEventAt != nil && b.FirstEventAt == nil:
			return 1
		case a.FirstEventAt != nil && !a.FirstEventAt.Equal(*b.FirstEventAt):
			return b.FirstEventAt.Compare(*a.FirstEventAt)
		}
		return cmp.Compare(a.SessionID, b.SessionID)
	})
	return list, nil
}

// listing is summary in the listing's fields.
func listing(summary *historypb.SessionSummary) SessionListing {
	l := SessionListing{
		SessionID: summary.GetSessionId(), FeedStatus: summary.GetFeedStatus().String(), FeedError: summary.FeedError,
		IdleSince: timeOf(summary.GetIdleSince()), FirstEventAt: timeOf(summary.GetFirstEventAt()),
		LastEventAt: timeOf(summary.GetLastEventAt()),
	}
	if summary.LastTurnStatus != nil {
		l.LastTurnStatus = new(summary.GetLastTurnStatus().String())
	}
	if attached := summary.GetAttached(); attached != nil {
		harness := attached.GetSpec().GetPlacement().GetEnvironmentHosted().GetHarness()
		if attached.GetSpec().GetPlacement().GetCentralSamplerV1() != nil {
			harness = sessionpb.Harness_HARNESS_CENTRAL_SAMPLER
		} else if harness == sessionpb.Harness_HARNESS_UNSPECIFIED {
			harness = attached.GetHistoricalHarness()
		}
		l.Runner = &RunnerSnapshot{
			Harness: harness.String(), HarnessState: attached.GetHarnessState().String(),
			LaunchOutcome: attached.GetLaunchOutcome().String(),
		}
		if turn := attached.GetActiveTurnId(); turn != "" {
			l.Runner.ActiveTurnID = &turn
		}
	}
	return l
}

func timeOf(timestamp *timestamppb.Timestamp) *time.Time {
	if timestamp == nil {
		return nil
	}
	return new(timestamp.AsTime())
}

// readError is a failed read as the attempt's outcome. A read has no effect, so its outcome is never unknown: it
// failed, and the caller may ask again.
func readError(service string, err error) error {
	return serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_READ_FAILED, "reading the %s: %v", service, err)
}

// sessionForRead ties both authorities' evidence to the live Sandbox incarnation before reading history.
func (e *Executor) sessionForRead(ctx context.Context, backend backendClients, ref contract.SandboxRef, sessionID string) (*environmentpb.EnvironmentDescriptor, *dispatcherpb.GetSessionResponse, *historypb.SessionSummary, error) {
	environment, err := e.requireSandbox(ctx, backend, ref)
	if err != nil {
		return nil, nil, nil, err
	}
	session, err := backend.dispatcher.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: sessionID})
	if err != nil && status.Code(err) != codes.NotFound {
		return nil, nil, nil, readError("Session Dispatcher", err)
	}
	summary, err := backend.history.GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: sessionID})
	if err != nil && status.Code(err) != codes.NotFound {
		return nil, nil, nil, readError("History Service", err)
	}
	// The incarnations the Session's session and its history tie it to, as far as each is known.
	var tied []string
	if session != nil {
		target := sessionplacement.Target(session.GetSession().GetPlacement())
		tied = append(tied, target.GetUid())
	}
	if written := summary.GetSandbox(); written != nil && written.Uid != nil {
		tied = append(tied, *written.Uid)
	}
	if len(tied) == 0 || slices.ContainsFunc(tied, func(uid string) bool { return uid != string(ref.UID) }) {
		return nil, nil, nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SESSION_NOT_FOUND, "no Session %s of Sandbox %q incarnation %s is known",
			sessionID, ref.Name, ref.UID)
	}
	return environment, session, summary, nil
}
