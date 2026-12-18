package environmentruntimeclient

import (
	"context"
	"os"
	"testing"
	"time"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// recordingRuntime is a fake Environment Runtime server that records each call's metadata.
type recordingRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	received chan metadata.MD
}

func (r *recordingRuntime) GetStatus(ctx context.Context, _ *sessionpb.GetStatusRequest) (*sessionpb.EnvironmentRuntimeStatus, error) {
	incoming, _ := metadata.FromIncomingContext(ctx)
	r.received <- incoming
	return &sessionpb.EnvironmentRuntimeStatus{}, nil
}

// serve starts the recording Environment Runtime server behind the Environments SVID and returns a Config that calls
// it with the Session Dispatcher's SVID.
func serve(t *testing.T) (Config, *recordingRuntime) {
	t.Helper()
	ca := peertlstesting.NewCA(t)
	credentials, err := ca.Issue(t, peertls.SandboxControllerURI).ServerCredentials(peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{received: make(chan metadata.MD, 4)}
	server := grpc.NewServer(grpc.Creds(credentials))
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, runtime)
	return Config{
		TLS:            ca.IssueClientTLS(t, peertls.SessionDispatcherURI, peertls.SandboxControllerURI),
		Target:         grpcserver.Serve(t, server),
		Timeout:        10 * time.Second,
		EnvironmentUID: "test-environment-uid",
	}, runtime
}

func getStatus(ctx context.Context, config Config) error {
	return WithClient(ctx, config, func(ctx context.Context, client environmentruntimepb.EnvironmentRuntimeClient) error {
		_, err := client.GetStatus(ctx, &sessionpb.GetStatusRequest{})
		return err
	})
}

func single(t *testing.T, md metadata.MD, key string) string {
	t.Helper()
	values := md.Get(key)
	if len(values) != 1 {
		t.Fatalf("%s = %q, want one value", key, values)
	}
	return values[0]
}

func TestServerSeesTheEnvironmentRoutingAndNoBearer(t *testing.T) {
	config, runtime := serve(t)
	config.ExpectedIncarnationUID = "test-incarnation-uid"
	if err := getStatus(t.Context(), config); err != nil {
		t.Fatal(err)
	}
	received := <-runtime.received
	if values := received.Get("authorization"); len(values) != 0 {
		t.Errorf("authorization = %q, want none on an SVID call", values)
	}
	for key, want := range map[string]string{
		EnvironmentUIDMetadataKey: "test-environment-uid",
		IncarnationUIDMetadataKey: "test-incarnation-uid",
	} {
		if got := single(t, received, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestCallerMetadataIsKeptAndIncarnationUIDIsOptional(t *testing.T) {
	config, runtime := serve(t)
	ctx := metadata.AppendToOutgoingContext(t.Context(), "test-caller-key", "test-caller-value")
	if err := getStatus(ctx, config); err != nil {
		t.Fatal(err)
	}
	received := <-runtime.received
	if got := single(t, received, "test-caller-key"); got != "test-caller-value" {
		t.Errorf("caller metadata = %q, want it forwarded", got)
	}
	if values := received.Get(IncarnationUIDMetadataKey); len(values) != 0 {
		t.Errorf("optional incarnation UID metadata = %q, want omitted", values)
	}
}

func TestExpandTarget(t *testing.T) {
	template := TargetTemplate()
	if got := ExpandTarget(template, "agentplane-staging"); got != "environments.agentplane-staging.svc:8082" {
		t.Fatalf("target = %q", got)
	}
}

func TestLiveCanaryRollback(t *testing.T) {
	path := t.TempDir() + "/environment-uid"
	embedded := &peertls.ClientTLS{ServerURI: "original"}
	checkEmbedded := func() {
		t.Helper()
		addr, tls, err := selectProxy("one", false, nil, "embedded", embedded, path)
		if err != nil || addr != "embedded" || tls != embedded {
			t.Fatalf("expected embedded route, got %q, %v", addr, err)
		}
	}
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	checkEmbedded()
	write("two")
	checkEmbedded()
	write("one\ntwo")
	checkEmbedded()
	write("one\n")
	addr, pinned, err := selectProxy("one", false, nil, "embedded", embedded, path)
	if err != nil || addr != "runtime-gateway:8082" || pinned == nil {
		t.Fatalf("expected live canary, got %q, %v", addr, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	checkEmbedded()
	if pinned.ServerURI != peertls.RuntimeProxyURI || embedded.ServerURI != "original" {
		t.Fatal("changed a pinned server identity")
	}
	if _, _, err := selectProxy("one", false, []string{"one"}, "embedded", nil, path); err == nil {
		t.Fatal("static canary accepted without TLS")
	}
}
