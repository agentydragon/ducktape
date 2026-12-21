package facade

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// Exercise the gateway with the Connection Service, which still serves HTTP.
type connections struct {
	pb.UnimplementedConnectionServiceServer
	mu            sync.Mutex
	authorization []string
	submitted     *pb.UpdateConnectionRequest
	unbound       string
	blockUnary    bool
	watchStarted  chan struct{}
	watchCanceled chan struct{}
}

func (d *connections) GetConnection(ctx context.Context, request *pb.GetConnectionRequest) (*pb.GetConnectionResponse, error) {
	d.mu.Lock()
	d.authorization = metadata.ValueFromIncomingContext(ctx, "authorization")
	d.mu.Unlock()
	if d.blockUnary {
		<-ctx.Done()
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	if request.GetConnectionId() == "missing" {
		return nil, status.Error(codes.NotFound, "connection not found")
	}
	return &pb.GetConnectionResponse{Connection: &pb.Connection{Id: request.GetConnectionId(), DisplayName: "test"}}, nil
}

func (d *connections) UpdateConnection(_ context.Context, request *pb.UpdateConnectionRequest) (*pb.UpdateConnectionResponse, error) {
	d.mu.Lock()
	d.submitted = request
	d.mu.Unlock()
	return &pb.UpdateConnectionResponse{Connection: &pb.Connection{Id: request.GetConnectionId(), DisplayName: request.GetDisplayName()}}, nil
}

func (d *connections) UnbindConnection(_ context.Context, request *pb.UnbindConnectionRequest) (*pb.UnbindConnectionResponse, error) {
	d.mu.Lock()
	d.unbound = request.GetConnectionId()
	d.mu.Unlock()
	return &pb.UnbindConnectionResponse{}, nil
}

func (d *connections) WatchConnections(_ *pb.WatchConnectionsRequest, stream grpc.ServerStreamingServer[pb.WatchConnectionsResponse]) error {
	if d.watchStarted != nil {
		close(d.watchStarted)
		<-stream.Context().Done()
		close(d.watchCanceled)
		return status.FromContextError(stream.Context().Err()).Err()
	}
	for _, frame := range []*pb.WatchConnectionsResponse{
		{Frame: &pb.WatchConnectionsResponse_Upsert{Upsert: &pb.Connection{Id: "connection-a"}}},
		{Frame: &pb.WatchConnectionsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}},
	} {
		if err := stream.Send(frame); err != nil {
			return err
		}
	}
	return nil
}

func serve(t *testing.T) (*connections, string) {
	t.Helper()
	return serveWithUnaryTimeout(t, 0, &connections{})
}

func serveWithUnaryTimeout(t *testing.T, unaryTimeout time.Duration, servicer *connections) (*connections, string) {
	t.Helper()
	serverAddr := grpcserver.ServeRegistered(t, func(server *grpc.Server) {
		pb.RegisterConnectionServiceServer(server, servicer)
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	handler, err := NewHandler(ctx, serverAddr, unaryTimeout, pb.RegisterConnectionServiceHandlerFromEndpoint)
	if err != nil {
		t.Fatal(err)
	}
	facade := httptest.NewServer(handler)
	t.Cleanup(facade.Close)
	return servicer, facade.URL
}

func TestUnaryTimeoutReturnsGatewayTimeout(t *testing.T) {
	_, facade := serveWithUnaryTimeout(t, 50*time.Millisecond, &connections{blockUnary: true})
	response := get(t, facade+"/v1/operator/connections/connection-1", "Bearer token-1")
	if response.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("status = %d, want %d", response.StatusCode, http.StatusGatewayTimeout)
	}
}

func TestUnaryTimeoutDoesNotBoundStreamAndRequestCancellationStillDoes(t *testing.T) {
	const unaryTimeout = 50 * time.Millisecond
	servicer := &connections{watchStarted: make(chan struct{}), watchCanceled: make(chan struct{})}
	_, facade := serveWithUnaryTimeout(t, unaryTimeout, servicer)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, facade+"/v1/operator/connections:watch", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer token-1")
	type result struct {
		response *http.Response
		err      error
	}
	completed := make(chan result, 1)
	go func() {
		response, requestErr := http.DefaultClient.Do(request)
		completed <- result{response: response, err: requestErr}
	}()
	select {
	case <-servicer.watchStarted:
	case <-time.After(time.Second):
		t.Fatal("server-streaming RPC did not start")
	}
	select {
	case <-servicer.watchCanceled:
		t.Fatal("unary timeout incorrectly bounded a streaming RPC")
	case <-time.After(3 * unaryTimeout):
	}
	cancel()
	select {
	case <-servicer.watchCanceled:
	case <-time.After(time.Second):
		t.Fatal("HTTP request cancellation did not cancel the streaming RPC")
	}
	select {
	case outcome := <-completed:
		if outcome.response != nil {
			_ = outcome.response.Body.Close()
		}
	case <-time.After(time.Second):
		t.Fatal("HTTP request did not finish after cancellation")
	}
}

func get(t *testing.T, url, authorization string) *http.Response {
	t.Helper()
	return send(t, http.MethodGet, url, authorization, "")
}

func send(t *testing.T, method, url, authorization, body string) *http.Response {
	t.Helper()
	request, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { response.Body.Close() })
	return response
}

func TestUnaryCallForwardsBearerAndAnswersJSON(t *testing.T) {
	servicer, facade := serve(t)
	response := get(t, facade+"/v1/operator/connections/connection-1", "Bearer token-1")
	var body struct {
		Connection struct {
			ID          string
			DisplayName string
		}
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || body.Connection.ID != "connection-1" || body.Connection.DisplayName != "test" {
		t.Fatalf("status %d, body %+v", response.StatusCode, body)
	}
	servicer.mu.Lock()
	defer servicer.mu.Unlock()
	if !slices.Equal(servicer.authorization, []string{"Bearer token-1"}) {
		t.Fatalf("servicer saw authorization %q", servicer.authorization)
	}
}

func TestGRPCStatusBecomesHTTPStatus(t *testing.T) {
	_, facade := serve(t)
	response := get(t, facade+"/v1/operator/connections/missing", "Bearer token-1")
	var body struct {
		Code int `json:"code"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusNotFound || body.Code != int(codes.NotFound) {
		t.Fatalf("status %d, body %+v", response.StatusCode, body)
	}
}

func TestServerStreamAnswersOneResultObjectPerLine(t *testing.T) {
	_, facade := serve(t)
	response := get(t, facade+"/v1/operator/connections:watch", "Bearer token-1")
	var frames []map[string]map[string]any
	lines := bufio.NewScanner(response.Body)
	for lines.Scan() {
		var frame map[string]map[string]any
		if err := json.Unmarshal(lines.Bytes(), &frame); err != nil {
			t.Fatalf("line %q: %v", lines.Bytes(), err)
		}
		frames = append(frames, frame)
	}
	if err := lines.Err(); err != nil {
		t.Fatal(err)
	}
	if len(frames) != 2 {
		t.Fatalf("frames %v", frames)
	}
	upsert, _ := frames[0]["result"]["upsert"].(map[string]any)
	if upsert["id"] != "connection-a" {
		t.Fatalf("first frame %v", frames[0])
	}
	if _, snapshotComplete := frames[1]["result"]["snapshotComplete"]; !snapshotComplete {
		t.Fatalf("second frame %v", frames[1])
	}
}

func TestUpdateTakesConnectionFromPathAndRestFromBody(t *testing.T) {
	servicer, facade := serve(t)
	response := send(t, http.MethodPatch, facade+"/v1/operator/connections/connection-1", "Bearer token-1",
		`{"expectedVersion": "3", "displayName": "hello"}`)
	var body struct {
		Connection struct{ DisplayName string }
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || body.Connection.DisplayName != "hello" {
		t.Fatalf("status %d, body %+v", response.StatusCode, body)
	}
	servicer.mu.Lock()
	defer servicer.mu.Unlock()
	if got := servicer.submitted; got.GetExpectedVersion() != 3 || got.GetConnectionId() != "connection-1" || got.GetDisplayName() != "hello" {
		t.Fatalf("servicer saw %v", got)
	}
}

func TestUnbindAcceptsAnEmptyBody(t *testing.T) {
	servicer, facade := serve(t)
	response := send(t, http.MethodPost, facade+"/v1/operator/connections/connection-2/unbind", "Bearer token-1", "{}")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status %d", response.StatusCode)
	}
	servicer.mu.Lock()
	defer servicer.mu.Unlock()
	if servicer.unbound != "connection-2" {
		t.Fatalf("servicer unbound %q", servicer.unbound)
	}
}

func TestUpdateRejectsTrailingJSONBeforeCallingServicer(t *testing.T) {
	servicer, facade := serve(t)
	response := send(t, http.MethodPatch, facade+"/v1/operator/connections/connection-1", "Bearer token-1",
		`{"expectedVersion": "3", "displayName": "hello"} {}`)
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want %d", response.StatusCode, http.StatusBadRequest)
	}
	servicer.mu.Lock()
	defer servicer.mu.Unlock()
	if servicer.submitted != nil {
		t.Fatalf("servicer received %v for a malformed request", servicer.submitted)
	}
}
