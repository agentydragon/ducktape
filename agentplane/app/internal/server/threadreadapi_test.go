package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	threadhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/threads"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type threadReadStoreFake struct {
	threadhttp.NoticeStore
	threadhttp.DraftStore
	rows  []threads.Thread
	limit int
	after *threads.PageCursor
	next  *threads.PageCursor
}

func (f *threadReadStoreFake) GetThread(_ context.Context, id uuid.UUID) (*threads.Thread, error) {
	for _, row := range f.rows {
		if row.ID == id {
			copy := row
			return &copy, nil
		}
	}
	return nil, nil
}

func (f *threadReadStoreFake) ListPage(_ context.Context, limit int, after *threads.PageCursor) (threads.Page, error) {
	f.limit, f.after = limit, after
	return threads.Page{Threads: f.rows, Next: f.next}, nil
}

func (f *threadReadStoreFake) Rename(_ context.Context, id uuid.UUID, name *string) (threads.Thread, error) {
	for index, row := range f.rows {
		if row.ID == id {
			f.rows[index].Name = name
			return f.rows[index], nil
		}
	}
	row := threads.Thread{ID: id, CreatedAt: time.Now(), Name: name}
	f.rows = append(f.rows, row)
	return row, nil
}

type threadReadDispatcherFake struct {
	session *dispatcherpb.Session
	err     error
	wantID  string
}

func (f *threadReadDispatcherFake) GetSession(_ context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	if request.GetSessionId() != f.wantID {
		return nil, status.Errorf(codes.Internal, "requested Session %q, want %q", request.GetSessionId(), f.wantID)
	}
	return &dispatcherpb.GetSessionResponse{Session: f.session}, f.err
}

func threadReadSession(id uuid.UUID) *dispatcherpb.Session {
	return &dispatcherpb.Session{SessionId: id.String()}
}

func TestThreadMetadataPageToken(t *testing.T) {
	// An App replica can serve the next page after a rollout.
	const previous = `{"listing":{},"created_at":"2026-01-01T00:00:00Z","id":"00000000-0000-0000-0000-000000000002"}`
	cursor := threads.PageCursor{ID: uuid.UUID{15: 2}, CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	store := &threadReadStoreFake{}
	handler := threadhttp.NewHandler(threadhttp.Dependencies{Store: store})
	for _, encoding := range []*base64.Encoding{base64.URLEncoding, base64.RawURLEncoding} {
		store.after = nil
		_, err := handler.ListThreadMetadata(t.Context(), &apppb.ListThreadMetadataRequest{PageToken: encoding.EncodeToString([]byte(previous))})
		if err != nil || store.after == nil || *store.after != cursor {
			t.Fatalf("resume from previous replica: cursor %v, err %v", store.after, err)
		}
	}
	for _, invalid := range []string{
		strings.Replace(previous, `"2026-01-01T00:00:00Z"`, "null", 1),
		strings.Replace(previous, `"listing":{},`, "", 1),
		strings.Replace(previous, `{}`, `{"sandbox_uid":"old"}`, 1),
		previous + "{}",
	} {
		_, err := handler.ListThreadMetadata(t.Context(), &apppb.ListThreadMetadataRequest{PageToken: base64.URLEncoding.EncodeToString([]byte(invalid))})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("accepted invalid cursor %s: %v", invalid, err)
		}
	}
}

func TestListThreadMetadataPagesAppRowsWithoutHistory(t *testing.T) {
	row := threads.Thread{ID: uuid.New(), CreatedAt: time.Unix(2, 0).UTC(), Name: proto.String("test-title")}
	cursor := threads.PageCursor{ID: row.ID, CreatedAt: row.CreatedAt}
	store := &threadReadStoreFake{rows: []threads.Thread{row}, next: &cursor}
	handler := threadhttp.NewHandler(threadhttp.Dependencies{Store: store})
	page, err := handler.ListThreadMetadata(t.Context(), &apppb.ListThreadMetadataRequest{})
	if err != nil || store.limit != 50 || store.after != nil {
		t.Fatalf("default request: limit %d, cursor %v, err %v", store.limit, store.after, err)
	}
	if len(page.Threads) != 1 || page.Threads[0].ThreadId != row.ID.String() || page.Threads[0].GetName() != *row.Name || page.NextPageToken == "" {
		t.Fatalf("default page: %v", page)
	}
	store.rows, store.next = nil, nil
	last, err := handler.ListThreadMetadata(t.Context(), &apppb.ListThreadMetadataRequest{Limit: threads.MaxPage, PageToken: page.NextPageToken})
	if err != nil || store.limit != threads.MaxPage || store.after == nil || *store.after != cursor || last.NextPageToken != "" {
		t.Fatalf("last page %v, limit %d, cursor %v, err %v", last, store.limit, store.after, err)
	}
	_, err = handler.ListThreadMetadata(t.Context(), &apppb.ListThreadMetadataRequest{Limit: threads.MaxPage + 1})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("oversized page: %v", err)
	}
}

type threadMetadataChangesFake struct {
	connected    atomic.Bool
	updates      chan struct{}
	unsubscribed chan struct{}
}

func (f *threadMetadataChangesFake) SubscribeKey(string, ...string) (<-chan struct{}, func(), error) {
	return f.Subscribe()
}
func (f *threadMetadataChangesFake) Connected() bool { return f.connected.Load() }

func (f *threadMetadataChangesFake) Subscribe(...string) (<-chan struct{}, func(), error) {
	return f.updates, func() { close(f.unsubscribed) }, nil
}

func TestThreadMetadataConnect(t *testing.T) {
	for _, stop := range []string{"cancel", "drain"} {
		t.Run(stop, func(t *testing.T) {
			fixture := testauth.New(t)
			changes := &threadMetadataChangesFake{updates: make(chan struct{}, 1), unsubscribed: make(chan struct{})}
			changes.connected.Store(true)
			row := threads.Thread{ID: uuid.New(), CreatedAt: time.Now()}
			server := newHTTPServer(fixture.Auth)
			handler := threadhttp.NewHandler(threadhttp.Dependencies{
				Store: &threadReadStoreFake{rows: []threads.Thread{row}}, Updates: changes, DrainDone: server.DrainDone(),
			})
			handler.RegisterRoutes(server)
			httpServer := httptest.NewServer(server.Handler(fixture.Auth))
			t.Cleanup(httpServer.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			base := httpServer.URL + "/upstream/app"
			list := connect.NewClient[apppb.ListThreadMetadataRequest, apppb.ListThreadMetadataResponse](httpServer.Client(), base+apppb.AppService_ListThreadMetadata_FullMethodName)
			watch := connect.NewClient[apppb.WatchThreadMetadataRequest, apppb.WatchThreadMetadataResponse](httpServer.Client(), base+apppb.AppService_WatchThreadMetadata_FullMethodName)
			request := connect.NewRequest(&apppb.ListThreadMetadataRequest{})
			if _, err := list.CallUnary(ctx, request); connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Fatalf("unauthenticated list: %v", err)
			}
			fixture.Authorize(&http.Request{Header: request.Header()})
			page, err := list.CallUnary(ctx, request)
			if err != nil || len(page.Msg.Threads) != 1 || page.Msg.Threads[0].ThreadId != row.ID.String() {
				t.Fatalf("list: %v, %v", page, err)
			}
			request.Msg.Limit = threads.MaxPage + 1
			if _, err := list.CallUnary(ctx, request); connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("oversized page: %v", err)
			}

			subscribe := connect.NewRequest(&apppb.WatchThreadMetadataRequest{})
			fixture.Authorize(&http.Request{Header: subscribe.Header()})
			stream, err := watch.CallServerStream(ctx, subscribe)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			for i, connected := range []bool{true, false, true} {
				if i > 0 {
					changes.connected.Store(connected)
					changes.updates <- struct{}{}
				}
				if !stream.Receive() || stream.Msg().Changed == nil || stream.Msg().UpdatesConnected != connected {
					t.Fatalf("watch: expected connected=%t, got %v, %v", connected, stream.Msg(), stream.Err())
				}
			}
			if stop == "cancel" {
				cancel()
			} else {
				server.BeginDrain()
				if stream.Receive() || stream.Err() != nil {
					t.Fatalf("drained watch: %v, %v", stream.Msg(), stream.Err())
				}
			}
			channeltest.ClosedWithin(t, 5*time.Second, changes.unsubscribed, "watch unsubscribe")
		})
	}
}

func TestThreadRenameWithoutHistorySession(t *testing.T) {
	id := uuid.New()
	store := &threadReadStoreFake{}
	handler := threadhttp.NewHandler(threadhttp.Dependencies{Store: store})
	if _, err := handler.RenameThread(t.Context(), &apppb.RenameThreadRequest{ThreadId: id.String(), Name: proto.String("test-renamed")}); err != nil {
		t.Fatal(err)
	}
	metadata, err := handler.GetThreadMetadata(t.Context(), &apppb.GetThreadMetadataRequest{ThreadId: id.String()})
	if err != nil || metadata.GetName() != "test-renamed" {
		t.Fatalf("metadata %v, %v", metadata, err)
	}
}

func TestThreadMutationConnect(t *testing.T) {
	id := uuid.New()
	store := &threadReadStoreFake{rows: []threads.Thread{{ID: id, CreatedAt: time.Now()}}}
	fixture := testauth.New(t)
	authentication := fixture.Auth
	server := newHTTPServer(authentication)
	threadMetadata := threadhttp.NewHandler(threadhttp.Dependencies{Store: store})
	threadMetadata.RegisterRoutes(server)
	handler := server.Handler(authentication)
	call := func(name *string, authorized bool) *httptest.ResponseRecorder {
		t.Helper()
		data, err := proto.Marshal(&apppb.RenameThreadRequest{ThreadId: id.String(), Name: name})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/upstream/app"+apppb.AppService_RenameThread_FullMethodName, bytes.NewReader(data))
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
	var metadata apppb.ThreadMetadata
	if err := proto.Unmarshal(response.Body.Bytes(), &metadata); err != nil || metadata.GetThreadId() != id.String() || metadata.GetName() != "title" {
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

// Each draft and notice operation requires both the requested Session and a verified operator.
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
		{"no operator", threadReadSession(id), nil, codes.Unauthenticated},
		{"different Session", threadReadSession(uuid.New()), nil, codes.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := threadhttp.NewHandler(threadhttp.Dependencies{Dispatcher: &threadReadDispatcherFake{wantID: id.String(), session: tc.session, err: tc.err}})
			_, err := h.AcknowledgeCommandNotice(t.Context(), &apppb.AcknowledgeCommandNoticeRequest{ThreadId: id.String(), Notice: notice})
			if status.Code(err) != tc.code {
				t.Fatalf("acknowledge: %v", err)
			}
			_, err = h.BatchGetCommandNoticeAcknowledgements(t.Context(), &apppb.BatchGetCommandNoticeAcknowledgementsRequest{ThreadId: id.String(), Notices: []*apppb.CommandNoticeRevision{notice}})
			if status.Code(err) != tc.code {
				t.Fatalf("lookup: %v", err)
			}
			_, err = h.ListCommandNoticeAcknowledgements(t.Context(), &apppb.ListCommandNoticeAcknowledgementsRequest{ThreadId: id.String()})
			if status.Code(err) != tc.code {
				t.Fatalf("history: %v", err)
			}
			attachment := &apppb.DraftAttachment{Target: &apppb.DraftAttachment_SessionId{SessionId: id.String()}}
			_, err = h.ListThreadDrafts(t.Context(), &apppb.ListThreadDraftsRequest{Attachment: attachment})
			if status.Code(err) != tc.code {
				t.Fatalf("list drafts: %v", err)
			}
			_, err = h.WriteThreadDraft(t.Context(), &apppb.WriteThreadDraftRequest{Attachment: attachment})
			if status.Code(err) != tc.code {
				t.Fatalf("write draft: %v", err)
			}
		})
	}
}

func TestOperatorPreferencesRequireBrowserLogin(t *testing.T) {
	fixture := testauth.New(t)
	server := newHTTPServer(fixture.Auth)
	h := threadhttp.NewHandler(threadhttp.Dependencies{})
	h.RegisterRoutes(server)
	handler := server.Handler(fixture.Auth)
	for _, procedure := range []string{
		apppb.AppService_AcknowledgeCommandNotice_FullMethodName, apppb.AppService_ListCommandNoticeAcknowledgements_FullMethodName, apppb.AppService_BatchGetCommandNoticeAcknowledgements_FullMethodName,
		apppb.AppService_ListDraftThreads_FullMethodName, apppb.AppService_ListThreadDrafts_FullMethodName, apppb.AppService_WriteThreadDraft_FullMethodName,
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
