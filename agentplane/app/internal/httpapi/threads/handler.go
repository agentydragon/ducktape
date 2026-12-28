// Package threads serves App-owned titles. Browsers join Session inventory
// and History summaries over Connect through the app.
package threads

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type OperatorThreadStateStore interface {
	AdvanceThreadSeen(context.Context, threadstore.OperatorScope, int64) error
	OperatorThreadStates(context.Context, threadstore.Operator) (map[string]threadstore.OperatorThreadState, error)
	SetThreadTitle(context.Context, threadstore.OperatorScope, string) error
}

// Store is the app-owned Thread metadata store.
type Store interface {
	NoticeStore
	DraftStore
	OperatorThreadStateStore
	GetThread(context.Context, uuid.UUID) (*threadstore.Thread, error)
	ListPage(context.Context, int, *threadstore.PageCursor) (threadstore.Page, error)
	Rename(context.Context, uuid.UUID, *string) (threadstore.Thread, error)
}

// SessionReader checks access to a Session for operator preferences.
type SessionReader interface {
	GetSession(context.Context, *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error)
}

// Updates reports the state of the connection that delivers database notifications.
type Updates interface {
	SubscribeKey(string, ...string) (<-chan struct{}, func(), error)
	Connected() bool
	Subscribe(channels ...string) (<-chan struct{}, func(), error)
}

// Dependencies are the concrete inputs needed to serve app-owned Thread metadata.
type Dependencies struct {
	ThreadPageSize int
	NoticePageSize uint32

	Store      Store
	Dispatcher SessionReader
	Updates    Updates
	DrainDone  <-chan struct{}
}

// Handler implements the app's Thread metadata RPCs and its typed watch stream.
type Handler struct {
	threadPageSize int
	noticePageSize uint32

	store      Store
	dispatcher SessionReader
	updates    Updates
	drainDone  <-chan struct{}
}

// NewHandler creates a Thread metadata handler from its owning stores and readers.
func NewHandler(dependencies Dependencies) *Handler {
	return &Handler{
		threadPageSize: dependencies.ThreadPageSize,
		noticePageSize: dependencies.NoticePageSize,

		store:      dependencies.Store,
		dispatcher: dependencies.Dispatcher,
		updates:    dependencies.Updates,
		drainDone:  dependencies.DrainDone,
	}
}

func threadTargetID(value string) (uuid.UUID, error) {
	id, err := canonicaluuid.ParseCanonical(value)
	if err != nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "thread_id must be a canonical UUID")
	}
	return id, nil
}

func verifiedOperator(ctx context.Context) (threadstore.Operator, error) {
	caller, ok := auth.CallerFromContext(ctx)
	if !ok || caller.Kind != auth.CallerOperator || caller.Issuer == "" || caller.Subject == "" {
		return threadstore.Operator{}, status.Error(codes.Unauthenticated, "Verified operator identity is required")
	}
	return threadstore.Operator{Issuer: caller.Issuer, Subject: caller.Subject}, nil
}

// Session draft presence, Session draft content and notices require the exact retained Session.
func (h *Handler) requireSession(ctx context.Context, threadID string) (uuid.UUID, error) {
	id, err := threadTargetID(threadID)
	if err != nil {
		return uuid.Nil, err
	}
	if h.dispatcher == nil {
		return uuid.Nil, status.Error(codes.Unavailable, "Session lookup is unavailable")
	}
	response, err := h.dispatcher.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: threadID})
	if err != nil {
		return uuid.Nil, err
	}
	if response.GetSession().GetSessionId() != threadID {
		return uuid.Nil, status.Error(codes.Unavailable, "Session lookup did not return the requested Session")
	}
	return id, nil
}

func (h *Handler) operatorScope(ctx context.Context, threadID string) (threadstore.OperatorScope, error) {
	id, err := h.requireSession(ctx, threadID)
	if err != nil {
		return threadstore.OperatorScope{}, err
	}
	operator, err := verifiedOperator(ctx)
	if err != nil {
		return threadstore.OperatorScope{}, err
	}
	return threadstore.OperatorScope{ThreadID: id, Operator: operator}, nil
}

func (h *Handler) RenameThread(ctx context.Context, request *apppb.RenameThreadRequest) (*apppb.RenameThreadResponse, error) {
	id, err := threadTargetID(request.GetThreadId())
	if err != nil {
		return nil, err
	}
	name := request.Name
	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if !utf8.ValidString(trimmed) || utf8.RuneCountInString(trimmed) > 200 {
			return nil, status.Error(codes.InvalidArgument, "Thread name must be at most 200 characters")
		}
		if trimmed == "" {
			name = nil
		} else {
			name = &trimmed
		}
	}
	thread, err := h.store.Rename(ctx, id, name)
	if err != nil {
		return nil, threadMutationRPCError(err)
	}
	return &apppb.RenameThreadResponse{Metadata: threadMetadataProto(thread)}, nil
}

func (h *Handler) GetThreadMetadata(ctx context.Context, request *apppb.GetThreadMetadataRequest) (*apppb.GetThreadMetadataResponse, error) {
	id, err := threadTargetID(request.GetThreadId())
	if err != nil {
		return nil, err
	}
	thread, err := h.store.GetThread(ctx, id)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "read Thread metadata", err)
	}
	if thread == nil {
		return nil, status.Error(codes.NotFound, "Thread metadata not found")
	}
	return &apppb.GetThreadMetadataResponse{Metadata: threadMetadataProto(*thread)}, nil
}

// readThreadMetadata reads every Thread, newest first.
func (h *Handler) readThreadMetadata(ctx context.Context) ([]*apppb.ThreadMetadata, error) {
	var threads []*apppb.ThreadMetadata
	var after *threadstore.PageCursor
	for {
		page, err := h.store.ListPage(ctx, h.threadPageSize, after)
		if err != nil {
			return nil, err
		}
		for _, thread := range page.Threads {
			threads = append(threads, threadMetadataProto(thread))
		}
		if page.Next == nil {
			return threads, nil
		}
		after = page.Next
	}
}

func threadMetadataProto(thread threadstore.Thread) *apppb.ThreadMetadata {
	return &apppb.ThreadMetadata{
		ThreadId: thread.ID.String(), CreatedAt: timestamppb.New(thread.CreatedAt), Name: thread.Name,
	}
}

func threadMutationRPCError(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "Upstream deadline expired")
	default:
		switch status.Code(err) {
		case codes.NotFound, codes.FailedPrecondition, codes.AlreadyExists, codes.Aborted, codes.InvalidArgument, codes.ResourceExhausted, codes.DeadlineExceeded, codes.Unavailable:
			return err
		}
		slog.Error("Thread metadata mutation failed", "error", err)
		return status.Error(codes.Internal, "Thread metadata could not be updated")
	}
}

var _ Store = (*threadstore.Store)(nil)
