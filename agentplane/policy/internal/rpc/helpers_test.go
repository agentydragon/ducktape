package rpc

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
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

// environmentRecord is one Environment incarnation as EnvironmentService describes it to the Environment checks.
type environmentRecord struct {
	namespace, name, uid string
	// identity is the Identity the Environment acts as; empty when it names none.
	identity, identityUID string
}

// testEnvironments is EnvironmentService's GetEnvironment over the Environments a test records.
type testEnvironments struct {
	mu           sync.Mutex
	environments map[types.NamespacedName]environmentRecord
	deleting     map[types.NamespacedName]time.Time
}

func newTestEnvironments(environments ...*environmentRecord) *testEnvironments {
	e := &testEnvironments{environments: map[types.NamespacedName]environmentRecord{}, deleting: map[types.NamespacedName]time.Time{}}
	for _, environment := range environments {
		e.record(environment)
	}
	return e
}

// record makes environment the incarnation of its name.
func (e *testEnvironments) record(environment *environmentRecord) {
	e.mu.Lock()
	defer e.mu.Unlock()
	key := types.NamespacedName{Namespace: environment.namespace, Name: environment.name}
	e.environments[key] = *environment
	delete(e.deleting, key)
}

// requestDeletion marks environment deleting, as EnvironmentService describes an Environment until its teardown ends.
func (e *testEnvironments) requestDeletion(environment *environmentRecord) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.deleting[types.NamespacedName{Namespace: environment.namespace, Name: environment.name}] = time.Now()
}

func (e *testEnvironments) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.GetEnvironmentResponse, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	uid := request.GetEnvironmentUid()
	var key types.NamespacedName
	var environment environmentRecord
	for k, candidate := range e.environments {
		if candidate.uid == uid {
			key, environment = k, candidate
			break
		}
	}
	if uid == "" || environment.uid != uid {
		return nil, status.Error(codes.NotFound, "environment not found")
	}
	descriptor := &environmentpb.EnvironmentDescriptor{Name: key.Name, Uid: uid, ObservedState: &environmentpb.EnvironmentObservedState{}}
	if environment.identity != "" {
		descriptor.IdentityName = proto.String(environment.identity)
	}
	if environment.identityUID != "" {
		descriptor.IdentityUid = proto.String(environment.identityUID)
	}
	if requested, deleting := e.deleting[key]; deleting {
		descriptor.ObservedState.DeletionRequestedAt = timestamppb.New(requested)
	}
	return &environmentpb.GetEnvironmentResponse{Environment: descriptor}, nil
}
