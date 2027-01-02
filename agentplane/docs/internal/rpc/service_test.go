package rpc

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const (
	indexMarkdown = "# Fixture guide index\n"
	guideMarkdown = "# Fixture guide\n"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "fixture"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{"index.md": indexMarkdown, "fixture/guide.md": guideMarkdown} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return &Service{Root: root, MaxBytes: 1024}
}

type anonymousWorkload struct{}

func (anonymousWorkload) ResolveSubject(context.Context) (auth.Subject, error) {
	return nil, status.Error(codes.Unauthenticated, "no registered workload in fixture")
}

type fixtureIdentities struct{}

func (fixtureIdentities) GetIdentityName(_ context.Context, uid string) (string, bool, error) {
	return "fixture-reader", uid == "fixture-uid", nil
}

func (fixtureIdentities) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	return "fixture-uid", name == "fixture-reader", nil
}

func TestGetGuideAdmitsDirectEdgeAndDelegatedSampler(t *testing.T) {
	ctx := t.Context()
	service := newTestService(t)
	conf := &delegationconfig.ServiceDelegation{ToolHosts: new(true)}
	methods, err := Methods(anonymousWorkload{}, fixtureIdentities{}, conf)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range grpcmethods.Of(pb.DocsService_ServiceDesc) {
		if _, ok := methods[method.Name]; !ok {
			t.Fatalf("missing policy for %s", method.Name)
		}
	}
	server := grpcmethods.ServeTLSWithOptions(t, time.Second, peertls.DocsURI, methods, requestvalidation.ServerOptions(), func(g *grpc.Server) {
		pb.RegisterDocsServiceServer(g, service)
	}, peertls.MCPEdgeURI, peertls.CentralSamplerURI, peertls.AppURI)
	client := pb.NewDocsServiceClient(server)
	edge := grpcmethods.Caller(ctx, peertls.MCPEdgeURI)
	index, err := client.GetGuide(edge, &pb.GetGuideRequest{})
	if err != nil || index.GetPath() != "/index.md" || index.GetMarkdown() != indexMarkdown {
		t.Fatalf("default guide = %v, %v", index, err)
	}
	for _, tc := range []struct {
		path string
		code codes.Code
	}{
		{"/fixture/missing.md", codes.NotFound},
		{"/fixture/../index.md", codes.InvalidArgument},
		{"fixture/guide.md", codes.InvalidArgument},
	} {
		if _, err := client.GetGuide(edge, &pb.GetGuideRequest{Path: tc.path}); status.Code(err) != tc.code {
			t.Fatalf("GetGuide(%q): got %v, want %s", tc.path, err, tc.code)
		}
	}
	if _, err := client.GetGuide(ctx, &pb.GetGuideRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("anonymous reader was not refused: %v", err)
	}
	for _, caller := range []string{peertls.AppURI, peertls.CentralSamplerURI} {
		_, err := client.GetGuide(grpcmethods.Caller(ctx, caller), &pb.GetGuideRequest{})
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("bare service %s was not refused: %v", caller, err)
		}
	}

	envelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Name: "fixture-reader", Uid: "fixture-uid"}},
		Provenance: &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{
			SessionId: "4d526bd8-cdb3-4652-a140-baad61bab9ff",
		}},
	}
	raw, err := auth.MarshalDelegation(envelope)
	if err != nil {
		t.Fatal(err)
	}
	sampler := metadata.AppendToOutgoingContext(grpcmethods.Caller(ctx, peertls.CentralSamplerURI), auth.DelegationMetadataKey, string(raw))
	guide, err := client.GetGuide(sampler, &pb.GetGuideRequest{Path: "/fixture/guide.md"})
	if err != nil || guide.GetPath() != "/fixture/guide.md" || guide.GetMarkdown() != guideMarkdown {
		t.Fatalf("delegated guide = %v, %v", guide, err)
	}
}

func TestLegacyHTTPReadsSameGuide(t *testing.T) {
	service := newTestService(t)
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{http.MethodGet, "/fixture/guide.md", guideMarkdown, http.StatusOK},
		{http.MethodGet, "/index.md", indexMarkdown, http.StatusOK},
		{http.MethodGet, "/fixture/../index.md", "404 page not found\n", http.StatusNotFound},
		{http.MethodPost, "/index.md", "method not allowed\n", http.StatusMethodNotAllowed},
	} {
		w := httptest.NewRecorder()
		service.LegacyHTTP().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil))
		resp := w.Result()
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != tc.code || string(body) != tc.body || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s = %d, %q, %v", tc.method, tc.path, resp.StatusCode, body, err)
		}
	}
}
