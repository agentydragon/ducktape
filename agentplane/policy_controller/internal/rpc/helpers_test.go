package rpc

import (
	"context"
	"sync"
	"testing"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/types"
)

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// startInformers runs service's Watch informers for the rest of the test.
func startInformers(t *testing.T, service *Service) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { _ = service.Start(ctx); close(stopped) }()
	t.Cleanup(func() { cancel(); <-stopped })
}

func refusalViolations(err error) []string {
	var named []string
	for _, detail := range status.Convert(err).Details() {
		if failure, ok := detail.(*errdetails.PreconditionFailure); ok {
			for _, violation := range failure.GetViolations() {
				named = append(named, violation.GetType()+"/"+violation.GetSubject())
			}
		}
	}
	return named
}

// sandboxRecord is one Sandbox incarnation as EnvironmentService describes it to the Sandbox checks.
type sandboxRecord struct {
	namespace, name, uid string
	// identity is the Identity the Sandbox acts as; empty when it names none.
	identity string
}

// testEnvironments is EnvironmentService's GetEnvironment over the Sandboxes a test records.
type testEnvironments struct {
	mu        sync.Mutex
	sandboxes map[types.NamespacedName]sandboxRecord
	deleting  map[types.NamespacedName]time.Time
}

func newTestEnvironments(sandboxes ...*sandboxRecord) *testEnvironments {
	e := &testEnvironments{sandboxes: map[types.NamespacedName]sandboxRecord{}, deleting: map[types.NamespacedName]time.Time{}}
	for _, sandbox := range sandboxes {
		e.record(sandbox)
	}
	return e
}

// record makes sandbox the incarnation of its name.
func (e *testEnvironments) record(sandbox *sandboxRecord) {
	e.mu.Lock()
	defer e.mu.Unlock()
	key := types.NamespacedName{Namespace: sandbox.namespace, Name: sandbox.name}
	e.sandboxes[key] = *sandbox
	delete(e.deleting, key)
}

// requestDeletion marks sandbox deleting, as EnvironmentService describes a Sandbox until its teardown ends.
func (e *testEnvironments) requestDeletion(sandbox *sandboxRecord) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.deleting[types.NamespacedName{Namespace: sandbox.namespace, Name: sandbox.name}] = time.Now()
}

func (e *testEnvironments) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.EnvironmentDescriptor, error) {
	target := request.GetTarget()
	key := types.NamespacedName{Namespace: target.GetNamespace(), Name: target.GetName()}
	e.mu.Lock()
	defer e.mu.Unlock()
	sandbox, ok := e.sandboxes[key]
	if !ok || sandbox.uid != target.GetUid() {
		return nil, status.Error(codes.NotFound, "environment not found")
	}
	descriptor := &environmentpb.EnvironmentDescriptor{Target: target, ObservedState: &environmentpb.EnvironmentObservedState{}}
	if sandbox.identity != "" {
		descriptor.IdentityName = proto.String(sandbox.identity)
	}
	if requested, deleting := e.deleting[key]; deleting {
		descriptor.ObservedState.DeletionRequestedAt = timestamppb.New(requested)
	}
	return descriptor, nil
}
