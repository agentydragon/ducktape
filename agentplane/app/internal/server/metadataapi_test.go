package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	drafthttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/drafts"
	metadatahttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/metadata"
	"github.com/agentydragon/ducktape/agentplane/app/internal/metadata"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type metadataStoreFake struct {
	metadatahttp.NoticeStore
	metadatahttp.OperatorThreadStateStore
	mu sync.Mutex
	// rows are in listing order, newest first.
	rows   []metadata.SessionMetadata
	limits []int
}

func (f *metadataStoreFake) GetSessionMetadata(_ context.Context, id uuid.UUID) (*metadata.SessionMetadata, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.ID == id {
			copy := row
			return &copy, nil
		}
	}
	return nil, nil
}

func (f *metadataStoreFake) ListPage(_ context.Context, limit int, after *metadata.PageCursor) (metadata.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limits = append(f.limits, limit)
	start := 0
	if after != nil {
		start = slices.IndexFunc(f.rows, func(row metadata.SessionMetadata) bool { return row.ID == after.ID }) + 1
	}
	end := min(start+limit, len(f.rows))
	page := metadata.Page{Sessions: slices.Clone(f.rows[start:end])}
	if end < len(f.rows) {
		last := f.rows[end-1]
		page.Next = &metadata.PageCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}

func (f *metadataStoreFake) Rename(_ context.Context, id uuid.UUID, name *string) (metadata.SessionMetadata, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for index, row := range f.rows {
		if row.ID == id {
			f.rows[index].Name = name
			return f.rows[index], nil
		}
	}
	row := metadata.SessionMetadata{ID: id, CreatedAt: time.Now(), Name: name}
	f.rows = append([]metadata.SessionMetadata{row}, f.rows...)
	return row, nil
}

type metadataDispatcherFake struct {
	session *dispatcherpb.Session
	err     error
	wantID  string
}

func (f *metadataDispatcherFake) GetSession(_ context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	if request.GetSessionId() != f.wantID {
		return nil, status.Errorf(codes.Internal, "requested Session %q, want %q", request.GetSessionId(), f.wantID)
	}
	return &dispatcherpb.GetSessionResponse{Session: f.session}, f.err
}

func metadataSession(id uuid.UUID) *dispatcherpb.Session {
	return &dispatcherpb.Session{SessionId: id.String()}
}

type sessionMetadataChangesFake struct {
	connected    atomic.Bool
	updates      chan struct{}
	unsubscribed chan struct{}
}

func (f *sessionMetadataChangesFake) SubscribeKey(string, ...string) (<-chan struct{}, func(), error) {
	return f.Subscribe()
}
func (f *sessionMetadataChangesFake) Connected() bool { return f.connected.Load() }

func (f *sessionMetadataChangesFake) Subscribe(...string) (<-chan struct{}, func(), error) {
	return f.updates, func() { close(f.unsubscribed) }, nil
}

func TestSessionMetadataConnect(t *testing.T) {
	for _, stop := range []string{"cancel", "drain"} {
		t.Run(stop, func(t *testing.T) {
			fixture := testauth.New(t)
			changes := &sessionMetadataChangesFake{updates: make(chan struct{}, 1), unsubscribed: make(chan struct{})}
			changes.connected.Store(true)
			// Equal timestamps exercise the ID tiebreaker across three short pages.
			store := &metadataStoreFake{}
			for range 5 {
				store.rows = append(store.rows, metadata.SessionMetadata{ID: uuid.New(), CreatedAt: time.Unix(1, 0).UTC()})
			}
			server := newHTTPServer(fixture.Auth)
			handler := metadatahttp.NewHandler(metadatahttp.Dependencies{SessionPageSize: 2, Store: store, Updates: changes, DrainDone: server.DrainDone()})
			handler.RegisterRoutes(server)
			httpServer := httptest.NewServer(server.Handler(fixture.Auth))
			t.Cleanup(httpServer.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			watch := connect.NewClient[apppb.WatchSessionMetadataRequest, apppb.WatchSessionMetadataResponse](
				httpServer.Client(), httpServer.URL+"/upstream/app"+apppb.AppService_WatchSessionMetadata_FullMethodName)
			unauthenticated, err := watch.CallServerStream(ctx, connect.NewRequest(&apppb.WatchSessionMetadataRequest{}))
			if err == nil && !unauthenticated.Receive() {
				err = unauthenticated.Err()
			}
			if connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Fatalf("unauthenticated watch: %v", err)
			}

			subscribe := connect.NewRequest(&apppb.WatchSessionMetadataRequest{})
			fixture.Authorize(&http.Request{Header: subscribe.Header()})
			stream, err := watch.CallServerStream(ctx, subscribe)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			// batch reads upserts through the next caught_up, each as "ID name".
			batch := func(connected bool) []string {
				t.Helper()
				var upserts []string
				for {
					if !stream.Receive() {
						t.Fatalf("watch ended: %v", stream.Err())
					}
					frame := stream.Msg()
					if frame.GetUpdatesConnected() != connected {
						t.Fatalf("frame %v: want updates_connected=%t", frame, connected)
					}
					if frame.GetCaughtUp() != nil {
						return upserts
					}
					if frame.GetUpsert() == nil {
						t.Fatalf("unexpected frame %v", frame)
					}
					upserts = append(upserts, frame.GetUpsert().GetSessionId()+" "+frame.GetUpsert().GetName())
				}
			}
			var opening []string
			for _, row := range store.rows {
				opening = append(opening, row.ID.String()+" ")
			}
			if got := batch(true); !slices.Equal(got, opening) {
				t.Fatalf("opening: got %d upserts, want every Session newest first", len(got))
			}

			store.mu.Lock()
			limits := slices.Clone(store.limits)
			store.mu.Unlock()
			if !slices.Equal(limits, []int{2, 2, 2}) {
				t.Fatalf("opening page sizes: %v", limits)
			}
			renamed := store.rows[4].ID
			if _, err := store.Rename(t.Context(), renamed, proto.String("test-renamed")); err != nil {
				t.Fatal(err)
			}
			created, err := store.Rename(t.Context(), uuid.New(), proto.String("test-created"))
			if err != nil {
				t.Fatal(err)
			}
			changes.connected.Store(false)
			changes.updates <- struct{}{}
			if got, want := batch(false), []string{created.ID.String() + " test-created", renamed.String() + " test-renamed"}; !slices.Equal(got, want) {
				t.Fatalf("changes: got %v, want %v", got, want)
			}
			// The listener's return wakes a reread that makes up the notification lost in the gap.
			gap, err := store.Rename(t.Context(), uuid.New(), proto.String("test-gap"))
			if err != nil {
				t.Fatal(err)
			}
			changes.connected.Store(true)
			changes.updates <- struct{}{}
			if got, want := batch(true), []string{gap.ID.String() + " test-gap"}; !slices.Equal(got, want) {
				t.Fatalf("reconnect: got %v, want %v", got, want)
			}
			changes.updates <- struct{}{}
			if got := batch(true); len(got) != 0 {
				t.Fatalf("a wake without changes sent %v", got)
			}

			if stop == "cancel" {
				cancel()
			} else {
				server.BeginDrain()
				if !stream.Receive() || stream.Msg().GetReconnectRequired() == nil {
					t.Fatalf("drain: want reconnect_required, got %v, %v", stream.Msg(), stream.Err())
				}
				if stream.Receive() || stream.Err() != nil {
					t.Fatalf("drained watch: %v, %v", stream.Msg(), stream.Err())
				}
			}
			channeltest.ClosedWithin(t, 5*time.Second, changes.unsubscribed, "watch unsubscribe")
		})
	}
}

func TestSessionRenameWithoutHistorySession(t *testing.T) {
	id := uuid.New()
	store := &metadataStoreFake{}
	handler := metadatahttp.NewHandler(metadatahttp.Dependencies{Store: store})
	// App metadata exists once the operator renames a Session, whatever History holds for it.
	if _, err := handler.GetSessionMetadata(t.Context(), &apppb.GetSessionMetadataRequest{SessionId: id.String()}); status.Code(err) != codes.NotFound {
		t.Fatalf("metadata before rename: %v, want NotFound", err)
	}
	if _, err := handler.RenameSession(t.Context(), &apppb.RenameSessionRequest{SessionId: id.String(), Name: proto.String("test-renamed")}); err != nil {
		t.Fatal(err)
	}
	metadata, err := handler.GetSessionMetadata(t.Context(), &apppb.GetSessionMetadataRequest{SessionId: id.String()})
	if err != nil || metadata.GetMetadata().GetName() != "test-renamed" {
		t.Fatalf("metadata %v, %v", metadata, err)
	}
}

func TestSessionMutationConnect(t *testing.T) {
	id := uuid.New()
	store := &metadataStoreFake{rows: []metadata.SessionMetadata{{ID: id, CreatedAt: time.Now()}}}
	fixture := testauth.New(t)
	authentication := fixture.Auth
	server := newHTTPServer(authentication)
	sessionMetadata := metadatahttp.NewHandler(metadatahttp.Dependencies{Store: store})
	sessionMetadata.RegisterRoutes(server)
	handler := server.Handler(authentication)
	call := func(name *string, authorized bool) *httptest.ResponseRecorder {
		t.Helper()
		data, err := proto.Marshal(&apppb.RenameSessionRequest{SessionId: id.String(), Name: name})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/upstream/app"+apppb.AppService_RenameSession_FullMethodName, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/proto")
		req.Header.Set("Connect-Protocol-Version", "1")
		if authorized {
			fixture.Authorize(req)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	response := call(proto.String("  title  "), false)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized rename: %d %s", response.Code, response.Body.String())
	}
	response = call(proto.String("  title  "), true)
	if response.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", response.Code, response.Body.String())
	}
	var renamed apppb.RenameSessionResponse
	if err := proto.Unmarshal(response.Body.Bytes(), &renamed); err != nil || renamed.GetMetadata().GetSessionId() != id.String() || renamed.GetMetadata().GetName() != "title" {
		t.Fatalf("renamed metadata = %s: %v", response.Body.String(), err)
	}
	response = call(nil, true)
	if response.Code != http.StatusOK || store.rows[0].Name != nil {
		t.Fatalf("clear name: %d %s", response.Code, response.Body.String())
	}
	response = call(proto.String(strings.Repeat("x", 201)), true)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("overlong rename: %d %s", response.Code, response.Body.String())
	}
}

// Each Session draft and notice operation requires both the requested Session and a verified operator.
func TestDraftAndNoticeScope(t *testing.T) {
	id := uuid.New()
	notice := &apppb.CommandNoticeRevision{CommandId: "c", ReceiptVersion: proto.Int64(40000000000000001)}
	for _, tc := range []struct {
		name    string
		session *dispatcherpb.Session
		err     error
		code    codes.Code
	}{
		{"missing Session", nil, status.Error(codes.NotFound, "Session missing"), codes.NotFound},
		{"forbidden", nil, status.Error(codes.PermissionDenied, "Session forbidden"), codes.PermissionDenied},
		{"missing reply", nil, nil, codes.Unavailable},
		{"no operator", metadataSession(id), nil, codes.Unauthenticated},
		{"different Session", metadataSession(uuid.New()), nil, codes.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dispatcher := &metadataDispatcherFake{wantID: id.String(), session: tc.session, err: tc.err}
			h := metadatahttp.NewHandler(metadatahttp.Dependencies{Dispatcher: dispatcher})
			draft := &drafthttp.Handler{Dispatcher: dispatcher}
			_, err := h.AcknowledgeCommandNotice(t.Context(), &apppb.AcknowledgeCommandNoticeRequest{SessionId: id.String(), Notice: notice})
			if status.Code(err) != tc.code {
				t.Fatalf("acknowledge: %v", err)
			}
			_, err = h.BatchGetCommandNoticeAcknowledgements(t.Context(), &apppb.BatchGetCommandNoticeAcknowledgementsRequest{SessionId: id.String(), Notices: []*apppb.CommandNoticeRevision{notice}})
			if status.Code(err) != tc.code {
				t.Fatalf("lookup: %v", err)
			}
			_, err = h.ListCommandNoticeAcknowledgements(t.Context(), &apppb.ListCommandNoticeAcknowledgementsRequest{SessionId: id.String()})
			if status.Code(err) != tc.code {
				t.Fatalf("history: %v", err)
			}
			attachment := &apppb.DraftAttachment{Target: &apppb.DraftAttachment_SessionId{SessionId: id.String()}}
			_, err = draft.ListDrafts(t.Context(), &apppb.ListDraftsRequest{Attachment: attachment})
			if status.Code(err) != tc.code {
				t.Fatalf("list drafts: %v", err)
			}
			_, err = draft.WriteDraft(t.Context(), &apppb.WriteDraftRequest{Attachment: attachment})
			if status.Code(err) != tc.code {
				t.Fatalf("write draft: %v", err)
			}
		})
	}
}

func TestOperatorPreferencesRequireBrowserLogin(t *testing.T) {
	fixture := testauth.New(t)
	server := newHTTPServer(fixture.Auth)
	h := metadatahttp.NewHandler(metadatahttp.Dependencies{})
	h.RegisterRoutes(server)
	(&drafthttp.Handler{}).RegisterRoutes(server)
	handler := server.Handler(fixture.Auth)
	for _, procedure := range []string{
		apppb.AppService_AcknowledgeCommandNotice_FullMethodName, apppb.AppService_ListCommandNoticeAcknowledgements_FullMethodName, apppb.AppService_BatchGetCommandNoticeAcknowledgements_FullMethodName,
		apppb.AppService_WatchOperatorThreadStates_FullMethodName, apppb.AppService_MarkThreadSeen_FullMethodName, apppb.AppService_SetThreadTitle_FullMethodName,
		apppb.AppService_ListDraftPresence_FullMethodName, apppb.AppService_ListDrafts_FullMethodName, apppb.AppService_WriteDraft_FullMethodName,
	} {
		for _, authorized := range []bool{false, true} {
			r := httptest.NewRequest(http.MethodPost, "/upstream/app"+procedure, nil)
			want := http.StatusUnauthorized
			if authorized {
				fixture.Authorize(r)
				want = http.StatusForbidden
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			if rec.Code != want {
				t.Fatalf("%s %s: %d, want %d", http.MethodPost, "/upstream/app"+procedure, rec.Code, want)
			}
		}
	}
}
