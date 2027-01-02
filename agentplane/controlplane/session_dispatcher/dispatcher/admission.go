package dispatcher

import (
	"context"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// AdmissionMethods restricts the historical Session catalog, archival, and options updates to the App.
// Closing and reopening use a separate rule and still check the caller's control access.
func AdmissionMethods(appOnly, controlRule auth.Rule) auth.Methods {
	return auth.Methods{
		dispatcherpb.SessionDispatcherService_SetupThreadSubscription_FullMethodName:    appOnly,
		dispatcherpb.SessionDispatcherService_ArchiveHistoricalSession_FullMethodName:   appOnly,
		dispatcherpb.SessionDispatcherService_UnarchiveHistoricalSession_FullMethodName: appOnly,
		dispatcherpb.SessionDispatcherService_WatchHistoricalSessions_FullMethodName:    appOnly,
		dispatcherpb.SessionDispatcherService_CloseSession_FullMethodName:               controlRule,
		dispatcherpb.SessionDispatcherService_ReopenSession_FullMethodName:              controlRule,
		dispatcherpb.SessionDispatcherService_UpdateSessionOptions_FullMethodName:       appOnly,
		dispatcherpb.SessionDispatcherService_ArchiveSession_FullMethodName:             appOnly,
		dispatcherpb.SessionDispatcherService_UnarchiveSession_FullMethodName:           appOnly,
	}
}

func (s *Service) CloseSession(ctx context.Context, request *dispatcherpb.CloseSessionRequest) (*dispatcherpb.CloseSessionResponse, error) {
	session, err := s.controlAdmission(ctx, request.GetSessionId(), s.Store.CloseSession)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.CloseSessionResponse{Session: session}, nil
}

func (s *Service) ReopenSession(ctx context.Context, request *dispatcherpb.ReopenSessionRequest) (*dispatcherpb.ReopenSessionResponse, error) {
	session, err := s.controlAdmission(ctx, request.GetSessionId(), s.Store.ReopenSession)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.ReopenSessionResponse{Session: session}, nil
}

func (s *Service) ArchiveSession(ctx context.Context, request *dispatcherpb.ArchiveSessionRequest) (*dispatcherpb.ArchiveSessionResponse, error) {
	session, err := s.setAdmission(ctx, request.GetSessionId(), s.Store.ArchiveSession)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.ArchiveSessionResponse{Session: session}, nil
}

func (s *Service) UnarchiveSession(ctx context.Context, request *dispatcherpb.UnarchiveSessionRequest) (*dispatcherpb.UnarchiveSessionResponse, error) {
	session, err := s.setAdmission(ctx, request.GetSessionId(), s.Store.UnarchiveSession)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.UnarchiveSessionResponse{Session: session}, nil
}

type admissionChange func(context.Context, string, store.Caller) (*store.Session, error)

// controlAdmission changes the admission of a Session the caller runs as or has control access to.
func (s *Service) controlAdmission(ctx context.Context, sessionID string, change admissionChange) (*dispatcherpb.Session, error) {
	if err := required(sessionID); err != nil {
		return nil, err
	}
	caller, err := s.controlCaller(ctx)
	if err != nil {
		return nil, err
	}
	return s.changeAdmission(ctx, sessionID, caller, change)
}

func (s *Service) setAdmission(ctx context.Context, sessionID string, change admissionChange) (*dispatcherpb.Session, error) {
	if err := required(sessionID); err != nil {
		return nil, err
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := caller.(store.ServiceCaller); !ok {
		return nil, status.Error(codes.PermissionDenied, "only a service may change a Session's admission")
	}
	return s.changeAdmission(ctx, sessionID, caller, change)
}

func (s *Service) changeAdmission(ctx context.Context, sessionID string, caller store.Caller, change admissionChange) (*dispatcherpb.Session, error) {
	row, err := change(ctx, sessionID, caller)
	if err != nil {
		return nil, apiError(err)
	}
	return s.describeSession(ctx, row)
}

// abortClosedTurn interrupts the turn a closed Session's activity shows as running, through the same
// delivery an `InterruptTurn` command takes but without a queue slot: the queue is held. It never wakes
// an Environment, since an Environment that is not Ready runs no turn. The command ID names the turn, so a repeat
// is the same command.
func (w *DeliveryWorker) abortClosedTurn(ctx context.Context, session *store.Session, environment EnvironmentSnapshot) error {
	turn := describeActivity(session).GetObserved().GetActiveTurnId()
	if turn == "" || environment.Blocker != "" {
		return nil
	}
	command := &commandpb.Command{CommandId: "close-abort:" + session.SessionID + ":" + turn, Operation: &commandpb.Command_InterruptTurn{
		InterruptTurn: &commandpb.InterruptTurn{TurnId: turn},
	}}
	if _, err := w.Delivery.Deliver(ctx, environment, session.SessionID, command); err != nil {
		w.Logger.Warn("cannot interrupt the turn of a closed Session", "session_id", session.SessionID, "turn_id", turn, "error", err)
		w.backoff(session.SessionID, command.GetCommandId())
		return nil
	}
	w.clearRetry(session.SessionID)
	return nil
}
