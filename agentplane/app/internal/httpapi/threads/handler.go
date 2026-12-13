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
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	threadstore "github.com/agentydragon/ducktape/agentplane/app/internal/threads"

	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	gatewayruntime "github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	threadMaxPageSize = 200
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

// Updates subscribes to app-owned database change notifications.
type Updates interface {
	Subscribe(channels ...string) (<-chan struct{}, func(), error)
}

// Dependencies are the concrete inputs needed to serve app-owned Thread metadata.
type Dependencies struct {
	Store            Store
	Dispatcher       SessionReader
	Updates          Updates
	UpdatesConnected func() bool
	DrainDone        <-chan struct{}
}

// Handler implements the app's Thread metadata RPCs and its typed watch stream.
type Handler struct {
	// The generated in-process gateway accepts the full aggregate service interface. This owner
	// intentionally implements only Thread methods; all other RPCs stay unimplemented here and are
	// not mounted by RegisterRoutes.
	apppb.UnimplementedAppServiceServer
	store            Store
	dispatcher       SessionReader
	updates          Updates
	updatesConnected func() bool
	drainDone        <-chan struct{}
}

// NewHandler creates a Thread metadata handler from its owning stores and readers.
func NewHandler(dependencies Dependencies) *Handler {
	return &Handler{
		store: dependencies.Store, dispatcher: dependencies.Dispatcher,
		updates: dependencies.Updates, updatesConnected: dependencies.UpdatesConnected,
		drainDone: dependencies.DrainDone,
	}
}

type threadListing struct{}

type threadPageToken struct {
	Listing   threadListing `json:"listing"`
	CreatedAt time.Time     `json:"created_at"`
	ID        uuid.UUID     `json:"id"`
}

// WatchHandler streams Thread metadata updates with the generated gateway's ProtoJSON encoder.
func (h *Handler) WatchHandler(mux *gatewayruntime.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		ctx := gatewayruntime.NewServerMetadataContext(request.Context(), gatewayruntime.ServerMetadata{})
		_, marshaler := gatewayruntime.MarshalerForRequest(mux, request)
		watch, err := h.newThreadMetadataWatch(ctx)
		if watch != nil {
			defer watch.unsubscribe()
		}
		gatewayruntime.ForwardResponseStream(ctx, mux, marshaler, w, request, func() (proto.Message, error) {
			if err != nil {
				return nil, err
			}
			return watch.next()
		})
	})
}

func threadTargetID(value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || id.String() != value {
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

func (h *Handler) GetThreadMetadata(ctx context.Context, request *apppb.ThreadMetadataTarget) (*apppb.ThreadMetadata, error) {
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
	if limit < 1 || limit > threadMaxPageSize {
		return nil, status.Errorf(codes.InvalidArgument, "limit must be between 1 and %d", threadMaxPageSize)
	}
	listing := threadListing{}
	var token *string
	if request.GetPageToken() != "" {
		value := request.GetPageToken()
		token = &value
	}
	after, err := decodeThreadPageToken(token, listing)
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
		response.NextPageToken, err = encodeThreadPageToken(listing, page.Next.CreatedAt, page.Next.ID)
		if err != nil {
			return nil, status.Error(codes.Internal, "encode Thread metadata page token")
		}
	}
	return response, nil
}

type threadMetadataWatch struct {
	ctx         context.Context
	updates     <-chan struct{}
	unsubscribe func()
	handler     *Handler
	initial     bool
}

func (h *Handler) newThreadMetadataWatch(ctx context.Context) (*threadMetadataWatch, error) {
	if h.updates == nil {
		return nil, status.Error(codes.Unavailable, "Thread metadata updates are unavailable")
	}
	updates, unsubscribe, err := h.updates.Subscribe(threadstore.UpdatesChannel)
	if err != nil {
		return nil, status.Error(codes.Internal, "subscribe to Thread metadata updates")
	}
	return &threadMetadataWatch{ctx: ctx, updates: updates, unsubscribe: unsubscribe, handler: h, initial: true}, nil
}

func (w *threadMetadataWatch) next() (*apppb.WatchThreadMetadataResponse, error) {
	if !w.initial {
		select {
		case <-w.ctx.Done():
			return nil, status.FromContextError(w.ctx.Err()).Err()
		case <-w.handler.drainDone:
			return nil, io.EOF
		case <-w.updates:
		}
	}
	w.initial = false
	connected := w.handler.updatesConnected != nil && w.handler.updatesConnected()
	return &apppb.WatchThreadMetadataResponse{
		Changed: &emptypb.Empty{}, UpdatesConnected: connected,
	}, nil
}

func threadMetadataProto(thread threadstore.Thread) *apppb.ThreadMetadata {
	return &apppb.ThreadMetadata{
		ThreadId: thread.ID.String(), CreatedAt: timestamppb.New(thread.CreatedAt), Name: thread.Name,
	}
}

var (
	errMalformedThreadPageToken = errors.New("malformed Thread page token")
	errMismatchedThreadListing  = errors.New("Thread page token was issued for another listing")
)

func decodeThreadPageToken(token *string, listing threadListing) (*threadstore.PageCursor, error) {
	if token == nil {
		return nil, nil
	}
	data, err := base64.URLEncoding.DecodeString(*token)
	if err != nil {
		data, err = base64.RawURLEncoding.DecodeString(*token)
		if err != nil {
			return nil, errMalformedThreadPageToken
		}
	}
	var value threadPageToken
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, errMalformedThreadPageToken
	}
	for _, field := range []string{"listing", "created_at", "id"} {
		if _, ok := fields[field]; !ok {
			return nil, errMalformedThreadPageToken
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return nil, errMalformedThreadPageToken
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errMalformedThreadPageToken
	}
	if value.Listing != listing {
		return nil, errMismatchedThreadListing
	}
	return &threadstore.PageCursor{CreatedAt: value.CreatedAt, ID: value.ID}, nil
}

func encodeThreadPageToken(listing threadListing, created time.Time, id uuid.UUID) (string, error) {
	data, err := json.Marshal(threadPageToken{Listing: listing, CreatedAt: created, ID: id})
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
