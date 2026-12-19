// Package threads serves App-owned titles. Browsers join Session inventory
// and History summaries through the owning services' HTTP facades.
package threads

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"

	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Store is the app-owned Thread metadata store.
type Store interface {
	NoticeStore
	DraftStore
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
	Connected() bool
	Subscribe(channels ...string) (<-chan struct{}, func(), error)
}

// Dependencies are the concrete inputs needed to serve app-owned Thread metadata.
type Dependencies struct {
	Store      Store
	Dispatcher SessionReader
	Updates    Updates
	DrainDone  <-chan struct{}
}

// Handler implements the app's Thread metadata RPCs and its typed watch stream.
type Handler struct {
	// The generated in-process gateway accepts the full aggregate service interface. This owner
	// intentionally implements only Thread methods; all other RPCs stay unimplemented here and are
	// not mounted by RegisterRoutes.
	apppb.UnimplementedAppServiceServer
	store      Store
	dispatcher SessionReader
	updates    Updates
	drainDone  <-chan struct{}
}

// NewHandler creates a Thread metadata handler from its owning stores and readers.
func NewHandler(dependencies Dependencies) *Handler {
	return &Handler{
		store:      dependencies.Store,
		dispatcher: dependencies.Dispatcher,
		updates:    dependencies.Updates,
		drainDone:  dependencies.DrainDone,
	}
}

// Older App replicas require the empty listing object even though the
// metadata API no longer has filters. All three fields must be present.
type threadPageToken struct {
	Listing   *struct{}  `json:"listing"`
	CreatedAt *time.Time `json:"created_at"`
	ID        *uuid.UUID `json:"id"`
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

// Draft presence, draft content and notices all require the exact retained Session.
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

func (h *Handler) RenameThread(ctx context.Context, request *apppb.RenameThreadRequest) (*apppb.ThreadMetadata, error) {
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
	return threadMetadataProto(thread), nil
}

func (h *Handler) GetThreadMetadata(ctx context.Context, request *apppb.GetThreadMetadataRequest) (*apppb.ThreadMetadata, error) {
	id, err := threadTargetID(request.GetThreadId())
	if err != nil {
		return nil, err
	}
	thread, err := h.store.GetThread(ctx, id)
	if err != nil {
		return nil, status.Error(codes.Internal, "read Thread metadata")
	}
	if thread == nil {
		return nil, status.Error(codes.NotFound, "Thread metadata not found")
	}
	return threadMetadataProto(*thread), nil
}

func (h *Handler) ListThreadMetadata(ctx context.Context, request *apppb.ListThreadMetadataRequest) (*apppb.ListThreadMetadataResponse, error) {
	limit := int(request.GetLimit())
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > threadstore.MaxPage {
		return nil, status.Errorf(codes.InvalidArgument, "limit must be between 1 and %d", threadstore.MaxPage)
	}
	after, err := decodeThreadPageToken(request.GetPageToken())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	page, err := h.store.ListPage(ctx, limit, after)
	if err != nil {
		return nil, status.Error(codes.Internal, "list Thread metadata")
	}
	response := &apppb.ListThreadMetadataResponse{Threads: make([]*apppb.ThreadMetadata, 0, len(page.Threads))}
	for _, thread := range page.Threads {
		response.Threads = append(response.Threads, threadMetadataProto(thread))
	}
	if page.Next != nil {
		response.NextPageToken, err = encodeThreadPageToken(page.Next)
		if err != nil {
			return nil, status.Error(codes.Internal, "encode Thread metadata page token")
		}
	}
	return response, nil
}

func threadMetadataProto(thread threadstore.Thread) *apppb.ThreadMetadata {
	return &apppb.ThreadMetadata{
		ThreadId: thread.ID.String(), CreatedAt: timestamppb.New(thread.CreatedAt), Name: thread.Name,
	}
}

var errMalformedThreadPageToken = errors.New("malformed Thread page token")

func decodeThreadPageToken(token string) (*threadstore.PageCursor, error) {
	if token == "" {
		return nil, nil
	}
	data, err := base64.URLEncoding.DecodeString(token)
	if err != nil {
		data, err = base64.RawURLEncoding.DecodeString(token)
		if err != nil {
			return nil, errMalformedThreadPageToken
		}
	}
	var value threadPageToken
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil || value.Listing == nil || value.CreatedAt == nil || value.ID == nil {
		return nil, errMalformedThreadPageToken
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errMalformedThreadPageToken
	}
	return &threadstore.PageCursor{CreatedAt: *value.CreatedAt, ID: *value.ID}, nil
}

func encodeThreadPageToken(cursor *threadstore.PageCursor) (string, error) {
	data, err := json.Marshal(threadPageToken{Listing: &struct{}{}, CreatedAt: &cursor.CreatedAt, ID: &cursor.ID})
	if err != nil {
		return "", err
	}
	return base64.URLEncoding.EncodeToString(data), nil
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
