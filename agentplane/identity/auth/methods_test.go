package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

func checkAnonymousCalls(t *testing.T, methods auth.Methods, admissionTimeout time.Duration, want codes.Code) {
	t.Helper()
	server := grpc.NewServer(methods.ServerOptions(admissionTimeout)...)
	grpcserver.RegisterHealthProbe(server, func(ctx context.Context) error {
		if caller, err := auth.Caller(ctx); err == nil {
			t.Errorf("anonymous call carried caller %+v", caller)
		}
		return nil
	})
	client := healthpb.NewHealthClient(grpcserver.ConnectInMemory(t, server))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for _, rpc := range grpcserver.HealthCalls(client) {
		if err := rpc.Call(ctx); status.Code(err) != want {
			t.Errorf("%s returned %v, want %v", rpc.Method, err, want)
		}
	}
}

func TestAMethodNoRuleListsIsRefusedBeforeResolvingItsSubject(t *testing.T) {
	resolver := new(unusedSubjectResolver)
	for name, methods := range map[string]auth.Methods{
		"unlisted":      {healthpb.Health_List_FullMethodName: auth.AnySubject(resolver)},
		"the zero Rule": {healthpb.Health_Check_FullMethodName: {}, healthpb.Health_Watch_FullMethodName: {}},
	} {
		t.Run(name, func(t *testing.T) {
			checkAnonymousCalls(t, methods, 0, codes.PermissionDenied)
		})
	}
	if calls := resolver.calls.Load(); calls != 0 {
		t.Fatalf("%d subject lookups for methods no Rule admits to", calls)
	}
}

// An Action reads a marked error as the receiver's reply; an unmarked one may be a lost write.
func TestAdmissionRefusalIsAMarkedReply(t *testing.T) {
	server := grpc.NewServer(auth.Methods{}.ServerOptions(0)...)
	grpcserver.RegisterHealthProbe(server, func(context.Context) error { return nil })
	client := healthpb.NewHealthClient(grpcserver.ConnectInMemory(t, server))
	var trailers metadata.MD
	_, err := client.Check(t.Context(), &healthpb.HealthCheckRequest{}, grpc.Trailer(&trailers))
	reply, marked := actionstatus.Reply(trailers, err)
	if status.Code(err) != codes.PermissionDenied || !marked || reply.RPCError.Code != "PERMISSION_DENIED" {
		t.Fatalf("refused Check = %v, trailers %v; want a marked PERMISSION_DENIED reply", err, trailers)
	}
}

func TestHealthMethodsNeedNoBearer(t *testing.T) {
	checkAnonymousCalls(t, auth.HealthMethods(), 0, codes.OK)
}

type waitingSubjectResolver struct{}

func (waitingSubjectResolver) ResolveSubject(ctx context.Context) (auth.Subject, error) {
	<-ctx.Done()
	return nil, status.FromContextError(ctx.Err()).Err()
}

func TestTheAdmissionTimeoutBoundsSubjectResolution(t *testing.T) {
	rule := auth.AnySubject(waitingSubjectResolver{})
	checkAnonymousCalls(t, auth.Methods{
		healthpb.Health_Check_FullMethodName: rule, healthpb.Health_Watch_FullMethodName: rule,
	}, 50*time.Millisecond, codes.DeadlineExceeded)
}

func TestCallerRefusesACallWithoutAccountProof(t *testing.T) {
	if _, err := auth.Caller(context.Background()); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("Caller without an admission: %v", err)
	}
}

// legacyServiceAccountEnvelope encodes the former field-1 effective ServiceAccount caller using
// protobuf wire primitives. Current generated code reserves and ignores that field, so admission
// must reject it as an envelope with no effective Identity.
func legacyServiceAccountEnvelope() []byte {
	appendBytes := func(target []byte, number protowire.Number, value []byte) []byte {
		target = protowire.AppendTag(target, number, protowire.BytesType)
		return protowire.AppendBytes(target, value)
	}
	account := appendBytes(nil, 1, []byte(testNamespace))
	account = appendBytes(account, 2, []byte("test-caller"))
	serviceAccount := appendBytes(nil, 1, account)
	serviceAccount = appendBytes(serviceAccount, 2, []byte("old-service-account-uid"))
	delegation := appendBytes(nil, 1, serviceAccount)
	action := appendBytes(nil, 1, []byte("11111111-1111-4111-8111-111111111111"))
	action = appendBytes(action, 2, []byte("22222222-2222-4222-8222-222222222222"))
	return appendBytes(delegation, 5, action)
}

type identityUIDReaderFunc func(context.Context, string) (string, bool, error)

func (read identityUIDReaderFunc) GetIdentityName(ctx context.Context, uid string) (string, bool, error) {
	return read(ctx, uid)
}

func (read identityUIDReaderFunc) GetIdentityUID(ctx context.Context, name string) (string, bool, error) {
	return read(ctx, name)
}
