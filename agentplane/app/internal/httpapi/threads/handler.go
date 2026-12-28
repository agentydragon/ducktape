// Package threads serves App-owned titles. Browsers join Session inventory
// and History summaries over Connect through the app.
package threads

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/internal/httpapi"
	"github.com/agentydragon/ducktape/agentplane/app/internal/preferences"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type OperatorThreadStateStore interface {
	AdvanceThreadSeen(context.Context, threadstore.OperatorScope, int64) error
	OperatorThreadStates(context.Context, preferences.Operator) (map[string]threadstore.OperatorThreadState, error)
	SetThreadTitle(context.Context, threadstore.OperatorScope, string) error
}

// Store is the app-owned Thread metadata store.
type Store interface {
	NoticeStore
	OperatorThreadStateStore
	GetThread(context.Context, uuid.UUID) (*threadstore.Thread, error)
	ListPage(context.Context, int, *threadstore.PageCursor) (threadstore.Page, error)
	Rename(context.Context, uuid.UUID, *string) (threadstore.Thread, error)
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
	Dispatcher httpapi.SessionReader
	Updates    Updates
	DrainDone  <-chan struct{}
}

// Handler implements the app's Thread metadata RPCs and its typed watch stream.
type Handler struct {
	threadPageSize int
	noticePageSize uint32

	store      Store
	dispatcher httpapi.SessionReader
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

func (h *Handler) operatorScope(ctx context.Context, threadID string) (threadstore.OperatorScope, error) {
	id, err := httpapi.RequireSession(ctx, h.dispatcher, threadID)
	if err != nil {
		return threadstore.OperatorScope{}, err
	}
	operator, err := httpapi.VerifiedOperator(ctx)
	if err != nil {
		return threadstore.OperatorScope{}, err
	}
	return threadstore.OperatorScope{ThreadID: id, Operator: operator}, nil
}

func (h *Handler) RenameThread(ctx context.Context, request *apppb.RenameThreadRequest) (*apppb.RenameThreadResponse, error) {
	id, err := httpapi.PreferenceTargetID(request.GetThreadId())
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
	id, err := httpapi.PreferenceTargetID(request.GetThreadId())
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
