package electricproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fakeHistory struct {
	summary   *historypb.SessionSummary
	err       error
	sessionID string
}

func (h *fakeHistory) GetSessionSummary(_ context.Context, r *historypb.GetSessionSummaryRequest, _ ...grpc.CallOption) (*historypb.SessionSummary, error) {
	h.sessionID = r.GetSessionId()
	return h.summary, h.err
}

func mustElectricHandler(t *testing.T, client *http.Client, serverURL string, history HistoryReader) http.Handler {
	t.Helper()
	proxy, err := NewElectricProxy(client, serverURL, history)
	if err != nil {
		t.Fatal(err)
	}
	return proxy.Handler()
}

func TestElectricRequiresCurrentHistoryProjection(t *testing.T) {
	const threadID = "00000000-0000-0000-0000-000000abcdef"
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unavailable thread reached Electric")
	}))
	defer server.Close()
	for _, test := range []struct {
		name    string
		summary *historypb.SessionSummary
		err     error
		want    int
	}{
		{"not materialized", &historypb.SessionSummary{}, nil, http.StatusGone},
		{"unknown session", nil, status.Error(codes.NotFound, "missing"), http.StatusGone},
		{"unavailable", nil, status.Error(codes.Unavailable, "offline"), http.StatusInternalServerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			history := &fakeHistory{summary: test.summary, err: test.err}
			handler := mustElectricHandler(t, server.Client(), server.URL, history)
			// An empty requested epoch must not match an absent optional field.
			request := httptest.NewRequest(http.MethodGet, "/threads/"+strings.ToUpper(threadID)+"/sync/entities?projection_epoch=", nil)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if got := history.sessionID; got != threadID {
				t.Errorf("History session = %q, want %q", got, threadID)
			}
			if response.Code != test.want {
				t.Errorf("status = %d, want %d", response.Code, test.want)
			}
		})
	}
}

func TestElectricEntityForwardPinsThreadAndStreamsFilteredResponse(t *testing.T) {
	const threadID = "00000000-0000-0000-0000-000000abcdef"
	const epoch = "projection-7"
	var seenQuery url.Values
	var seenHeaders http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenQuery = r.URL.Query()
		seenHeaders = r.Header.Clone()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/shape" {
			t.Errorf("upstream request = %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Electric-Offset", "7_0")
		w.Header().Set("Electric-Up-To-Date", "true")
		w.Header().Set("ETag", `"shape"`)
		w.Header().Set("X-Private", "drop")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "streamed electric body")
	}))
	defer server.Close()
	history := &fakeHistory{summary: &historypb.SessionSummary{ProjectionEpoch: new(epoch)}}
	mux := mustElectricHandler(t, server.Client(), server.URL, history)

	request := httptest.NewRequest(http.MethodGet,
		"/threads/"+strings.ToUpper(threadID)+"/sync/entities?projection_epoch="+epoch+"&offset=now&handle=h&live=true&live_sse=true&experimental_live_sse=true&cursor=c&expired_handle=old&cache-buster=b&log=changes_only",
		nil)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Electric-Protocol-Version", "1.0")
	request.Header.Set("Cookie", "browser-session")
	request.Header.Set("Authorization", "browser-credential")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)

	if history.sessionID != threadID {
		t.Fatalf("History looked up %q, want %q", history.sessionID, threadID)
	}
	if response.Code != http.StatusPartialContent || response.Body.String() != "streamed electric body" {
		t.Fatalf("response = %d %q", response.Code, response.Body.String())
	}
	for key, want := range map[string]string{
		"Electric-Offset": "7_0", "Electric-Up-To-Date": "true", "ETag": `"shape"`,
		"Cache-Control": "private, no-cache", "Content-Type": "application/json",
	} {
		if got := response.Header().Get(key); got != want {
			t.Errorf("response %s = %q, want %q", key, got, want)
		}
	}
	if response.Header().Get("X-Private") != "" {
		t.Error("private upstream header was forwarded")
	}
	for key, want := range map[string]string{
		"table": "thread_entity", "columns": entityColumns, "where": entityWhere,
		"replica": "full", "log": "changes_only", "queryable_columns": entityColumns,
		"params[1]": threadID, "params[2]": epoch,
	} {
		if got := seenQuery.Get(key); got != want {
			t.Errorf("upstream query %s = %q, want %q", key, got, want)
		}
	}
	for key, want := range map[string]string{
		"offset": "now", "handle": "h", "live": "true", "live_sse": "true",
		"experimental_live_sse": "true", "cursor": "c", "expired_handle": "old", "cache-buster": "b",
	} {
		if got := seenQuery.Get(key); got != want {
			t.Errorf("passthrough query %s = %q, want %q", key, got, want)
		}
	}
	if seenQuery.Has("projection_epoch") {
		t.Error("app-only projection_epoch was forwarded")
	}
	if seenHeaders.Get("Electric-Protocol-Version") != "1.0" || seenHeaders.Get("Accept") != "application/json" {
		t.Errorf("allowed Electric request headers missing: %v", seenHeaders)
	}
	if seenHeaders.Get("Cookie") != "" || seenHeaders.Get("Authorization") != "" {
		t.Errorf("browser credentials crossed Electric proxy: %v", seenHeaders)
	}
	if seenHeaders.Get("Accept-Encoding") != "identity" {
		t.Errorf("Accept-Encoding = %q", seenHeaders.Get("Accept-Encoding"))
	}
}

func TestElectricSubsetIsValidatedAndForwarded(t *testing.T) {
	const threadID = "00000000-0000-0000-0000-000000000002"
	const epoch = "epoch"
	var forwarded SubsetRequest
	var forwardedQuery url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s", r.Method)
		}
		forwardedQuery = r.URL.Query()
		if err := json.NewDecoder(r.Body).Decode(&forwarded); err != nil {
			t.Errorf("decode forwarded subset: %v", err)
		}
		w.WriteHeader(http.StatusNotModified)
	}))
	defer server.Close()
	history := &fakeHistory{summary: &historypb.SessionSummary{ProjectionEpoch: new(epoch)}}
	mux := mustElectricHandler(t, server.Client(), server.URL, history)
	for _, test := range []struct{ where, value string }{
		{"entity_index < $1", "40"},
		{"entity_kind = 'command' AND entity_id = ANY($1)", `{selected-command,"id-with-comma,quote\\\""}`},
	} {
		t.Run(test.where, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"where": test.where, "params": map[string]string{"1": test.value},
				"order_by": entityOrder, "limit": 200,
			})
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost,
				"/threads/"+threadID+"/sync/entities?projection_epoch="+epoch+"&offset=0_0&handle=h",
				strings.NewReader(string(body)))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("If-None-Match", `"etag"`)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != http.StatusNotModified || response.Body.Len() != 0 {
				t.Fatalf("response = %d %q", response.Code, response.Body.String())
			}
			if forwarded.Where == nil || *forwarded.Where != test.where || forwarded.Params["1"] != test.value ||
				forwarded.OrderBy == nil || *forwarded.OrderBy != entityOrder || forwarded.Limit == nil || *forwarded.Limit != 200 {
				t.Fatalf("forwarded subset = %+v", forwarded)
			}
			if forwardedQuery.Get("params[1]") != threadID || forwardedQuery.Get("params[2]") != epoch {
				t.Fatalf("pinned query parameters = %v", forwardedQuery)
			}
		})
	}
}

func TestElectricChunksPinsFieldAndAcceptsBoundedBodySubset(t *testing.T) {
	const threadID = "00000000-0000-0000-0000-000000000003"
	const epoch = "epoch"
	var query url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = io.WriteString(w, "[]")
	}))
	defer server.Close()
	history := &fakeHistory{summary: &historypb.SessionSummary{ProjectionEpoch: new(epoch)}}
	mux := mustElectricHandler(t, server.Client(), server.URL, history)
	where := "(owner_id = $1 AND generation = $2) OR (owner_id = $3 AND generation = $4)"
	body := `{"where":"` + where + `","params":{"1":"item-a","2":"4","3":"item-b","4":"5"}}`
	request := httptest.NewRequest(http.MethodPost,
		"/threads/"+threadID+"/sync/chunks/confirmed_input?projection_epoch="+epoch+"&offset=0_0",
		strings.NewReader(body))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "[]" {
		t.Fatalf("response = %d %q", response.Code, response.Body.String())
	}
	if query.Get("table") != "thread_payload_chunk" || query.Get("where") != chunkWhere || query.Get("params[3]") != "confirmed_input" {
		t.Fatalf("chunk shape was not pinned: %v", query)
	}
	if query.Get("params[1]") != threadID || query.Get("params[2]") != epoch {
		t.Fatalf("thread scope was not pinned: %v", query)
	}
}

func TestElectricRejectsUnpinnedRequestsBeforeUpstream(t *testing.T) {
	const threadID = "00000000-0000-0000-0000-000000000006"
	const epoch = "epoch"
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer server.Close()
	history := &fakeHistory{summary: &historypb.SessionSummary{ProjectionEpoch: new(epoch)}}
	mux := mustElectricHandler(t, server.Client(), server.URL, history)
	for _, test := range []struct {
		name string
		path string
		body string
		want int
	}{
		{"unknown query", "?projection_epoch=epoch&table=thread_entity", "", http.StatusBadRequest},
		{"duplicate offset", "?projection_epoch=epoch&offset=now&offset=old", "", http.StatusBadRequest},
		{"unsupported log", "?projection_epoch=epoch&log=full", "", http.StatusBadRequest},
		{"stale epoch", "?projection_epoch=retired", "", http.StatusGone},
		{"unknown subset field", "?projection_epoch=epoch", `{"offset":1}`, http.StatusUnprocessableEntity},
		{"unsafe entity subset", "?projection_epoch=epoch", `{"where":"true","order_by":"entity_index DESC","limit":1}`, http.StatusBadRequest},
		{"missing body param", "?projection_epoch=epoch", `{"where":"(owner_id = $1 AND generation = $2)","params":{"1":"x"}}`, http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			method := http.MethodGet
			if test.body != "" {
				method = http.MethodPost
			}
			request := httptest.NewRequest(method, "/threads/"+threadID+"/sync/entities"+test.path, strings.NewReader(test.body))
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("status = %d, body %q, want %d", response.Code, response.Body.String(), test.want)
			}
		})
	}
	if calls != 0 {
		t.Fatalf("invalid requests reached upstream %d times", calls)
	}
}

func TestSubsetLimitsAndRequestSize(t *testing.T) {
	for _, test := range []struct {
		name  string
		check func() error
		want  bool
	}{
		{"entity row maximum", func() error {
			return checkEntitySubset(SubsetRequest{OrderBy: new(entityOrder), Limit: new(SubsetRowLimit)})
		}, true},
		{"entity row overflow", func() error {
			return checkEntitySubset(SubsetRequest{OrderBy: new(entityOrder), Limit: new(SubsetRowLimit + 1)})
		}, false},
		{"body maximum", func() error { return checkBodySubset(bodySubset(SubsetBodyLimit)) }, true},
		{"body overflow", func() error { return checkBodySubset(bodySubset(SubsetBodyLimit + 1)) }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.check() == nil; got != test.want {
				t.Fatalf("accepted = %v, want %v", got, test.want)
			}
		})
	}

	const threadID = "00000000-0000-0000-0000-000000000007"
	history := &fakeHistory{summary: &historypb.SessionSummary{ProjectionEpoch: new("epoch")}}
	mux := mustElectricHandler(t, nil, "https://electric.invalid", history)
	largeBody := `{"where":"` + strings.Repeat("x", MaxSubsetRequestBytes) + `"}`
	request := httptest.NewRequest(http.MethodPost,
		"/threads/"+threadID+"/sync/entities?projection_epoch=epoch", strings.NewReader(largeBody))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize request status = %d", response.Code)
	}
}

func bodySubset(count int) SubsetRequest {
	var where strings.Builder
	params := make(map[string]string, count*2)
	for index := 1; index <= count; index++ {
		if index > 1 {
			where.WriteString(" OR ")
		}
		fmt.Fprintf(&where, "(owner_id = $%d AND generation = $%d)", 2*index-1, 2*index)
		params[strconv.Itoa(2*index-1)] = "owner"
		params[strconv.Itoa(2*index)] = "1"
	}
	value := where.String()
	return SubsetRequest{Where: &value, Params: params}
}
