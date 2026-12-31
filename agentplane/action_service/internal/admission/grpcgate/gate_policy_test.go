package grpcgate

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/linkage_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/web_push_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus/migrationspb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/status"
)

func TestGateExplicitlyClassifiesEveryRegisteredMethod(t *testing.T) {
	gate := New(Options{ErrorMapper: func(_ context.Context, err error) error { return err }})
	for _, tc := range []struct {
		name      string
		desc      grpc.ServiceDesc
		protected bool
	}{
		{"workload Action API", action_servicepb.ActionService_ServiceDesc, true},
		{"migration API", migrationspb.MigrationService_ServiceDesc, true},
		{"operator API", operator_action_servicepb.OperatorActionService_ServiceDesc, true},
		{"Web Push API", web_push_servicepb.WebPushService_ServiceDesc, true},
		{"health API", healthpb.Health_ServiceDesc, false},
		{"linkage API", linkage_servicepb.LinkageService_ServiceDesc, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, method := range grpcmethods.Of(tc.desc) {
				authenticate, ok := gate.authenticator(method.Name)
				if !ok || (authenticate != nil) != tc.protected {
					t.Errorf("%s has policy (authenticate=%t, listed=%t), want authenticate=%t and listed", method.Name, authenticate != nil, ok, tc.protected)
				}
			}
		})
	}
	if _, ok := gate.authenticator("/test.unregistered.Service/Call"); ok {
		t.Fatal("an unregistered method was admitted")
	}
}

type unlistedTestImplementation struct {
	grpc_testing.UnimplementedTestServiceServer
	calledUnary  atomic.Bool
	calledStream atomic.Bool
}

func (s *unlistedTestImplementation) UnaryCall(context.Context, *grpc_testing.SimpleRequest) (*grpc_testing.SimpleResponse, error) {
	s.calledUnary.Store(true)
	return &grpc_testing.SimpleResponse{}, nil
}

func (s *unlistedTestImplementation) StreamingOutputCall(_ *grpc_testing.StreamingOutputCallRequest, stream grpc_testing.TestService_StreamingOutputCallServer) error {
	s.calledStream.Store(true)
	return stream.Send(&grpc_testing.StreamingOutputCallResponse{})
}

func TestGateDeniesUnlistedRegisteredMethodsBeforeTheirHandlers(t *testing.T) {
	implementation := &unlistedTestImplementation{}
	gate := New(Options{ErrorMapper: func(_ context.Context, err error) error { return err }})
	server := grpc.NewServer(grpc.ChainUnaryInterceptor(gate.UnaryInterceptor), grpc.ChainStreamInterceptor(gate.StreamInterceptor))
	grpc_testing.RegisterTestServiceServer(server, implementation)
	serverAddr := grpcserver.Serve(t, server)
	connection := grpcserver.NewClient(t, serverAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	client := grpc_testing.NewTestServiceClient(connection)
	_, err := client.UnaryCall(ctx, &grpc_testing.SimpleRequest{})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatal(err)
	}
	stream, err := client.StreamingOutputCall(ctx, &grpc_testing.StreamingOutputCallRequest{})
	if err != nil {
		if status.Code(err) != codes.PermissionDenied {
			t.Fatal(err)
		}
	} else {
		_, err = stream.Recv()
		if status.Code(err) != codes.PermissionDenied {
			t.Fatal(err)
		}
	}
	if implementation.calledUnary.Load() || implementation.calledStream.Load() {
		t.Fatalf("unlisted handlers ran: unary=%t stream=%t", implementation.calledUnary.Load(), implementation.calledStream.Load())
	}
}

type recoveringCallers struct {
	Callers
	changed   chan struct{}
	available bool
}

func (*recoveringCallers) ActionAdmin(auth.Identity) bool { return false }

func (*recoveringCallers) IdentityForOperator(string, string) (auth.Identity, bool, error) {
	return auth.Identity{}, false, nil
}

func (*recoveringCallers) OperatorForIdentity(string) (store.OperatorPrincipal, bool, error) {
	return store.OperatorPrincipal{}, false, nil
}

func (c *recoveringCallers) PolicyHealth() (<-chan struct{}, bool) {
	return c.changed, c.available
}

func TestPolicyRecovery(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"granted", nil},
		{"revoked", ErrUnauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &recoveringCallers{changed: make(chan struct{})}
				g := New(Options{
					Callers: c, PolicyRecoveryWait: time.Second,
					ErrorMapper: func(_ context.Context, err error) error { return err },
				})
				defer g.Drain()
				calls := 0
				done := make(chan error, 1)
				go func() {
					_, err := g.admit(t.Context(), func(context.Context) (Admission, error) {
						calls++
						if !c.available {
							return Admission{}, errCallersUnavailable
						}
						return Admission{}, tc.want
					})
					done <- err
				}()
				synctest.Wait()
				c.available = true
				close(c.changed)
				if err := <-done; err != tc.want || calls != 2 {
					t.Fatalf("admission after recovery: %v, calls %d; want %v, 2", err, calls, tc.want)
				}
			})
		})
	}
}

func TestPolicyWaitBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &recoveringCallers{changed: make(chan struct{})}
		g := New(Options{
			Callers: c, PolicyRecoveryWait: time.Second,
			ErrorMapper: func(_ context.Context, err error) error { return err },
		})
		defer g.Drain()
		start := time.Now()
		go func() {
			time.Sleep(500 * time.Millisecond)
			synctest.Wait()
			old := c.changed
			c.changed = make(chan struct{})
			close(old)
		}()
		if err := g.waitForPolicy(t.Context()); err != errCallersUnavailable || time.Since(start) != time.Second {
			t.Fatalf("health change reset budget: %v after %v", err, time.Since(start))
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		if err := g.waitForPolicy(ctx); status.Code(err) != codes.DeadlineExceeded {
			t.Fatalf("earlier RPC deadline: %v", err)
		}
		go g.Drain()
		if err := g.waitForPolicy(t.Context()); err != ErrDraining {
			t.Fatalf("draining: %v", err)
		}
	})
}
