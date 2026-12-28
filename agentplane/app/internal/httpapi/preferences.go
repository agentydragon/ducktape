package httpapi

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/preferences"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SessionReader checks access to a Session for operator preferences.
type SessionReader interface {
	GetSession(context.Context, *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error)
}

func PreferenceTargetID(value string) (uuid.UUID, error) {
	id, err := canonicaluuid.ParseCanonical(value)
	if err != nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "thread_id must be a canonical UUID")
	}
	return id, nil
}

func VerifiedOperator(ctx context.Context) (preferences.Operator, error) {
	caller, ok := auth.CallerFromContext(ctx)
	if !ok || caller.Kind != auth.CallerOperator || caller.Issuer == "" || caller.Subject == "" {
		return preferences.Operator{}, status.Error(codes.Unauthenticated, "Verified operator identity is required")
	}
	return preferences.Operator{Issuer: caller.Issuer, Subject: caller.Subject}, nil
}

// Session draft presence, Session draft content and notices require the exact retained Session.
func RequireSession(ctx context.Context, dispatcher SessionReader, sessionID string) (uuid.UUID, error) {
	id, err := PreferenceTargetID(sessionID)
	if err != nil {
		return uuid.Nil, err
	}
	if dispatcher == nil {
		return uuid.Nil, status.Error(codes.Unavailable, "Session lookup is unavailable")
	}
	response, err := dispatcher.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: sessionID})
	if err != nil {
		return uuid.Nil, err
	}
	if response.GetSession().GetSessionId() != sessionID {
		return uuid.Nil, status.Error(codes.Unavailable, "Session lookup did not return the requested Session")
	}
	return id, nil
}
