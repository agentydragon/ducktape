// Package metadata serves App-owned titles. Browsers join Session inventory
// and History summaries over Connect through the app.
package metadata

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	metadatastore "github.com/agentydragon/ducktape/agentplane/app/internal/metadata"
	"github.com/agentydragon/ducktape/agentplane/app/internal/preferences"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type OperatorThreadStateStore interface {
	AdvanceThreadSeen(context.Context, metadatastore.OperatorScope, int64) error
	OperatorThreadStates(context.Context, preferences.Operator) (map[string]metadatastore.OperatorThreadState, error)
	SetThreadTitle(context.Context, metadatastore.OperatorScope, string) error
}

// Store is the app-owned Session metadata store.
type Store interface {
	NoticeStore
	OperatorThreadStateStore
	GetSessionMetadata(context.Context, uuid.UUID) (*metadatastore.SessionMetadata, error)
	ListPage(context.Context, int, *metadatastore.PageCursor) (metadatastore.Page, error)
	Rename(context.Context, uuid.UUID, *string) (metadatastore.SessionMetadata, error)
}

// Updates reports the state of the connection that delivers database notifications.
type Updates interface {
	SubscribeKey(string, ...string) (<-chan struct{}, func(), error)
	Connected() bool
	Subscribe(channels ...string) (<-chan struct{}, func(), error)
}

// Dependencies are the concrete inputs needed to serve app-owned Session metadata.
type Dependencies struct {
	SessionPageSize int
	NoticePageSize  uint32

	Store      Store
	Dispatcher httpapi.SessionReader
	Updates    Updates
	DrainDone  <-chan struct{}
}

// Handler implements the app's Session metadata RPCs and its typed watch stream.
type Handler struct {
	sessionPageSize int
	noticePageSize  uint32

	store      Store
	dispatcher httpapi.SessionReader
	updates    Updates
	drainDone  <-chan struct{}
}

// NewHandler creates a Session metadata handler from its owning stores and readers.
func NewHandler(dependencies Dependencies) *Handler {
	return &Handler{
		sessionPageSize: dependencies.SessionPageSize,
		noticePageSize:  dependencies.NoticePageSize,

		store:      dependencies.Store,
		dispatcher: dependencies.Dispatcher,
		updates:    dependencies.Updates,
		drainDone:  dependencies.DrainDone,
	}
}

func (h *Handler) sessionScope(ctx context.Context, sessionID string) (metadatastore.SessionScope, error) {
	id, err := httpapi.RequireSession(ctx, h.dispatcher, sessionID)
	if err != nil {
		return metadatastore.SessionScope{}, err
	}
	operator, err := httpapi.VerifiedOperator(ctx)
	if err != nil {
		return metadatastore.SessionScope{}, err
	}
	return metadatastore.SessionScope{SessionID: id, Operator: operator}, nil
}

func (h *Handler) RenameSession(ctx context.Context, request *apppb.RenameSessionRequest) (*apppb.RenameSessionResponse, error) {
	id, err := httpapi.PreferenceTargetID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	name := request.Name
	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if !utf8.ValidString(trimmed) || utf8.RuneCountInString(trimmed) > 200 {
			return nil, status.Error(codes.InvalidArgument, "Session name must be at most 200 characters")
		}
		if trimmed == "" {
			name = nil
		} else {
			name = &trimmed
		}
	}
	row, err := h.store.Rename(ctx, id, name)
	if err != nil {
		return nil, sessionMutationRPCError(err)
	}
	return &apppb.RenameSessionResponse{Metadata: sessionMetadataProto(row)}, nil
}

func (h *Handler) GetSessionMetadata(ctx context.Context, request *apppb.GetSessionMetadataRequest) (*apppb.GetSessionMetadataResponse, error) {
	id, err := httpapi.PreferenceTargetID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	row, err := h.store.GetSessionMetadata(ctx, id)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "read Session metadata", err)
	}
	if row == nil {
		return nil, status.Error(codes.NotFound, "Session metadata not found")
	}
	return &apppb.GetSessionMetadataResponse{Metadata: sessionMetadataProto(*row)}, nil
}

// readSessionMetadata reads every Session, newest first.
func (h *Handler) readSessionMetadata(ctx context.Context) ([]*apppb.SessionMetadata, error) {
	var rows []*apppb.SessionMetadata
	var after *metadatastore.PageCursor
	for {
		page, err := h.store.ListPage(ctx, h.sessionPageSize, after)
		if err != nil {
			return nil, err
		}
		for _, row := range page.Sessions {
			rows = append(rows, sessionMetadataProto(row))
		}
		if page.Next == nil {
			return rows, nil
		}
		after = page.Next
	}
}

func sessionMetadataProto(row metadatastore.SessionMetadata) *apppb.SessionMetadata {
	return &apppb.SessionMetadata{
		SessionId: row.ID.String(), CreatedAt: timestamppb.New(row.CreatedAt), Name: row.Name,
	}
}

func sessionMutationRPCError(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "Upstream deadline expired")
	default:
		switch status.Code(err) {
		case codes.NotFound, codes.FailedPrecondition, codes.AlreadyExists, codes.Aborted, codes.InvalidArgument, codes.ResourceExhausted, codes.DeadlineExceeded, codes.Unavailable:
			return err
		}
		slog.Error("Session metadata mutation failed", "error", err)
		return status.Error(codes.Internal, "Session metadata could not be updated")
	}
}

var _ Store = (*metadatastore.Store)(nil)
