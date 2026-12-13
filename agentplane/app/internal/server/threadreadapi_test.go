package server

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	apppb "github.com/agentydragon/ducktape/agentplane/app/appservicepb"
	threadhttp "github.com/agentydragon/ducktape/agentplane/app/internal/httpapi/threads"
	"github.com/agentydragon/ducktape/agentplane/app/internal/server/testauth"
	"github.com/agentydragon/ducktape/agentplane/app/internal/threads"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type threadReadStoreFake struct {
	threadhttp.NoticeStore
	threadhttp.DraftStore
	rows []threads.Thread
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
	page := threads.Page{Threads: make([]threads.Thread, 0, limit)}
	for _, row := range f.rows {
		if after != nil && !(row.CreatedAt.Before(after.CreatedAt) || (row.CreatedAt.Equal(after.CreatedAt) && row.ID.String() < after.ID.String())) {
			continue
		}
		if len(page.Threads) == limit {
			last := page.Threads[len(page.Threads)-1]
			page.Next = &threads.PageCursor{CreatedAt: last.CreatedAt, ID: last.ID}
			break
		}
		page.Threads = append(page.Threads, row)
	}
	return page, nil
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
	session     *dispatcherpb.Session
	err         error
	calls       int
	requestedID string
}

func (f *threadReadDispatcherFake) GetSession(_ context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	f.calls++
	f.requestedID = request.GetSessionId()
	return &dispatcherpb.GetSessionResponse{Session: f.session}, f.err
}

func threadReadIdleSession(id uuid.UUID) *dispatcherpb.Session {
	return &dispatcherpb.Session{SessionId: id.String(), Status: &dispatcherpb.SessionStatus{Activity: &dispatcherpb.SessionActivity{
		Kind: &dispatcherpb.SessionActivity_Observed{Observed: &harnesshostpb.Session{SessionId: id.String(), Host: &harnesshostpb.Session_EnvironmentHosted{
			EnvironmentHosted: &harnesshostpb.EnvironmentHostedSession{Setup: sessionpb.SetupState_SETUP_STATE_NOT_REQUIRED, Harness: &harnesshostpb.HarnessAttachment{State: harnesshostpb.HarnessAttachment_STATE_DETACHED}},
		}}},
	}}}
}

func TestThreadMetadataPageToken(t *testing.T) {
	// An App replica can serve the next page after a rollout.
	const previous = `{"listing":{},"created_at":"2026-01-01T00:00:00Z","id":"00000000-0000-0000-0000-000000000002"}`
	id := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	handler := threadhttp.NewHandler(threadhttp.Dependencies{Store: &threadReadStoreFake{rows: []threads.Thread{
		{ID: uuid.MustParse("00000000-0000-0000-0000-000000000002"), CreatedAt: created},
		{ID: id, CreatedAt: created},
	}}})
	for _, encoding := range []*base64.Encoding{base64.URLEncoding, base64.RawURLEncoding} {
		page, err := handler.ListThreadMetadata(t.Context(), &apppb.ListThreadMetadataRequest{PageToken: encoding.EncodeToString([]byte(previous))})
		if err != nil || len(page.Threads) != 1 || page.Threads[0].ThreadId != id.String() {
			t.Fatalf("resume from previous replica: page %v, err %v", page, err)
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
	ids := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	store := &threadReadStoreFake{rows: []threads.Thread{
		{ID: ids[0], CreatedAt: time.Unix(3, 0)},
		{ID: ids[1], CreatedAt: time.Unix(2, 0), Name: proto.String("test-title")},
		{ID: ids[2], CreatedAt: time.Unix(1, 0)},
	}}
	handler := threadhttp.NewHandler(threadhttp.Dependencies{Store: store})
	token := ""
	for index, id := range ids {
		page, err := handler.ListThreadMetadata(t.Context(), &apppb.ListThreadMetadataRequest{Limit: 1, PageToken: token})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Threads) != 1 || page.Threads[0].GetThreadId() != id.String() {
			t.Fatalf("page %d = %v", index, page)
		}
		if (page.NextPageToken != "") != (index < len(ids)-1) {
			t.Fatalf("page %d token = %q", index, page.NextPageToken)
		}

		token = page.NextPageToken
	}
	page, err := handler.ListThreadMetadata(t.Context(), &apppb.ListThreadMetadataRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Threads) != 3 || page.Threads[1].GetThreadId() != ids[1].String() || page.Threads[1].GetName() != "test-title" {
		t.Fatalf("default page = %v", page)
	}
}

type threadMetadataChangesFake struct {
	connected    atomic.Bool
	updates      chan struct{}
	unsubscribed chan struct{}
}

func (f *threadMetadataChangesFake) Connected() bool { return f.connected.Load() }

func (f *threadMetadataChangesFake) Subscribe(...string) (<-chan struct{}, func(), error) {
	return f.updates, func() { close(f.unsubscribed) }, nil
}

func TestThreadMetadataWatchStreamsUpdatesAndCloses(t *testing.T) {
	for _, stop := range []string{"cancel", "drain"} {
		t.Run(stop, func(t *testing.T) {
			fixture := testauth.New(t)
			authentication := fixture.Auth
			changes := &threadMetadataChangesFake{updates: make(chan struct{}, 1), unsubscribed: make(chan struct{})}
			changes.connected.Store(true)
			server := newHTTPServer(authentication)
			threadMetadata := threadhttp.NewHandler(threadhttp.Dependencies{
				Store: &threadReadStoreFake{}, Updates: changes, DrainDone: server.DrainDone(),
			})
			if err := threadMetadata.RegisterRoutes(server); err != nil {
				t.Fatal(err)
			}
			httpServer := httptest.NewServer(server.Handler(authentication))
			t.Cleanup(httpServer.Close)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, httpServer.URL+"/upstream/app/v1/threads:watch", nil)
			if err != nil {
				t.Fatal(err)
			}
			fixture.Authorize(request)
			request.Header.Set("Accept", "application/x-ndjson")
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("watch status = %d", response.StatusCode)
			}
			lines := bufio.NewReader(response.Body)
			readFrame := func(wantConnected bool) {
				t.Helper()
				line, err := lines.ReadBytes('\n')
				if err != nil {
					t.Fatal(err)
				}
				var frame struct {
					Result struct {
						Changed          json.RawMessage `json:"changed"`
						UpdatesConnected bool            `json:"updatesConnected"`
					} `json:"result"`
				}
				if err := json.Unmarshal(line, &frame); err != nil || string(frame.Result.Changed) != "{}" || frame.Result.UpdatesConnected != wantConnected {
					t.Fatalf("frame %s: %v", line, err)
				}
			}
			readFrame(true)
			changes.connected.Store(false)
			changes.updates <- struct{}{}
			readFrame(false)
			changes.connected.Store(true)
			changes.updates <- struct{}{}
			readFrame(true)
			if stop == "cancel" {
				cancel()
			} else {
				server.BeginDrain()
				if _, err := lines.ReadByte(); !errors.Is(err, io.EOF) {
					t.Fatalf("drained watch returned %v, want EOF", err)
				}
			}
			select {
			case <-changes.unsubscribed:
			case <-time.After(5 * time.Second):
				t.Fatal("watch did not unsubscribe")
			}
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
	metadata, err := handler.GetThreadMetadata(t.Context(), &apppb.ThreadMetadataTarget{ThreadId: id.String()})
	if err != nil || metadata.GetName() != "test-renamed" {
		t.Fatalf("metadata %v, %v", metadata, err)
	}
}

func TestThreadMutationGateway(t *testing.T) {
	id := uuid.New()
	store := &threadReadStoreFake{rows: []threads.Thread{{ID: id, CreatedAt: time.Now()}}}
	fixture := testauth.New(t)
	authentication := fixture.Auth
	server := newHTTPServer(authentication)
	threadMetadata := threadhttp.NewHandler(threadhttp.Dependencies{Store: store})
	if err := threadMetadata.RegisterRoutes(server); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler(authentication)
	path := "/upstream/app/v1/threads/" + id.String()
	call := func(method, path, body string, authorized bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authorized {
			fixture.Authorize(req)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}
	response := call(http.MethodPatch, path, `{"name":"  title  "}`, false)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized rename: %d %s", response.Code, response.Body.String())
	}
	response = call(http.MethodPatch, path, `{"name":"  title  "}`, true)
	if response.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", response.Code, response.Body.String())
	}
	var metadata struct {
		ThreadID string `json:"threadId"`
		Name     string `json:"name"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &metadata); err != nil || metadata.ThreadID != id.String() || metadata.Name != "title" {
		t.Fatalf("renamed metadata = %s: %v", response.Body.String(), err)
	}
	response = call(http.MethodPatch, path, `{}`, true)
	if response.Code != http.StatusOK || store.rows[0].Name != nil {
		t.Fatalf("clear name: %d %s", response.Code, response.Body.String())
	}
	response = call(http.MethodPatch, path, `{"name":"`+strings.Repeat("x", 201)+`"}`, true)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("overlong rename: %d %s", response.Code, response.Body.String())
	}
}

// The App stores the operator's attention only after it establishes access to the requested Session.
func TestNoticeAcknowledgementScope(t *testing.T) {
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
		{"different Session", threadReadIdleSession(uuid.New()), nil, codes.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := threadhttp.NewHandler(threadhttp.Dependencies{Dispatcher: &threadReadDispatcherFake{session: tc.session, err: tc.err}})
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
		})
	}
}

func TestNoticeAcknowledgementGatewayRequiresBrowserLogin(t *testing.T) {
	fixture := testauth.New(t)
	server := newHTTPServer(fixture.Auth)
	h := threadhttp.NewHandler(threadhttp.Dependencies{})
	if err := h.RegisterRoutes(server); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler(fixture.Auth)
	path := "/upstream/app/v1/threads/" + uuid.NewString() + "/notice-acknowledgements"
	for _, req := range []struct{ method, path string }{{"GET", path}, {"POST", path}, {"POST", path + ":batchGet"}} {
		for _, authorized := range []bool{false, true} {
			r := httptest.NewRequest(req.method, req.path, nil)
			want := http.StatusUnauthorized
			if authorized {
				fixture.Authorize(r)
				want = http.StatusForbidden
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			if rec.Code != want {
				t.Fatalf("%s %s: %d, want %d", req.method, req.path, rec.Code, want)
			}
		}
	}
}
