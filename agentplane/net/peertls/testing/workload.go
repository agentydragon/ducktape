package peertlstesting

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/spiffe/go-spiffe/v2/proto/spiffe/workload"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func ReadCertificateDER(t *testing.T, path string) []byte {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(contents)
	if block == nil {
		t.Fatalf("%s does not contain a PEM certificate", path)
	}
	if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		t.Fatal(err)
	}
	return block.Bytes
}

type WorkloadAPI struct {
	workload.UnimplementedSpiffeWorkloadAPIServer

	Endpoint    string
	initial     *workload.X509SVID
	bundle      []byte
	Updates     chan *workload.X509SVID
	streamStart chan string
	streamDone  chan struct{}
}

func NewWorkloadAPI(t *testing.T, config peertls.Config, identity string) *WorkloadAPI {
	t.Helper()
	path := filepath.Join(t.TempDir(), "workload.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	api := &WorkloadAPI{
		Endpoint: "unix://" + path, bundle: ReadCertificateDER(t, config.CAFile),
		Updates: make(chan *workload.X509SVID, 4), streamStart: make(chan string, 2),
		streamDone: make(chan struct{}, 2),
	}
	api.initial = api.SVID(t, config, identity)
	workload.RegisterSpiffeWorkloadAPIServer(server, api)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})
	return api
}

func (s *WorkloadAPI) FetchX509SVID(_ *workload.X509SVIDRequest, stream workload.SpiffeWorkloadAPI_FetchX509SVIDServer) error {
	defer func() { s.streamDone <- struct{}{} }()
	if err := requireWorkloadAPIMetadata(stream.Context()); err != nil {
		return err
	}
	s.streamStart <- "svid"
	if err := stream.Send(&workload.X509SVIDResponse{Svids: []*workload.X509SVID{s.initial}}); err != nil {
		return err
	}
	for {
		select {
		case update := <-s.Updates:
			if err := stream.Send(&workload.X509SVIDResponse{Svids: []*workload.X509SVID{update}}); err != nil {
				return err
			}
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
}

func (s *WorkloadAPI) FetchX509Bundles(_ *workload.X509BundlesRequest, stream workload.SpiffeWorkloadAPI_FetchX509BundlesServer) error {
	defer func() { s.streamDone <- struct{}{} }()
	if err := requireWorkloadAPIMetadata(stream.Context()); err != nil {
		return err
	}
	s.streamStart <- "bundles"
	if err := stream.Send(&workload.X509BundlesResponse{Bundles: map[string][]byte{"spiffe://agentplane": s.bundle}}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func requireWorkloadAPIMetadata(ctx context.Context) error {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok || len(md.Get("workload.spiffe.io")) != 1 || md.Get("workload.spiffe.io")[0] != "true" {
		return status.Error(codes.PermissionDenied, "workload.spiffe.io: true is required")
	}
	return nil
}

func (s *WorkloadAPI) WaitForStreamsToClose(t *testing.T) {
	t.Helper()
	seen := map[string]bool{}
	quiet := time.NewTimer(100 * time.Millisecond)
	defer quiet.Stop()
	for {
		select {
		case stream := <-s.streamStart:
			seen[stream] = true
			if !quiet.Stop() {
				select {
				case <-quiet.C:
				default:
				}
			}
			quiet.Reset(100 * time.Millisecond)
		case <-quiet.C:
			if !seen["svid"] {
				t.Fatal("Workload API source did not open the X.509 SVID stream")
			}
			goto streamsStarted
		}
	}
streamsStarted:
	for range seen {
		channeltest.ReceiveWithin(t, time.Second, s.streamDone, "Workload API stream shutdown")
	}
}

func (s *WorkloadAPI) SVID(t *testing.T, config peertls.Config, identity string) *workload.X509SVID {
	t.Helper()
	certificatePEM, err := os.ReadFile(config.CertFile)
	if err != nil {
		t.Fatal(err)
	}
	var certificates []byte
	for len(certificatePEM) != 0 {
		block, rest := pem.Decode(certificatePEM)
		if block == nil {
			break
		}
		certificates = append(certificates, block.Bytes...)
		certificatePEM = rest
	}
	keyPair, err := tls.LoadX509KeyPair(config.CertFile, config.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	privateKey, err := x509.MarshalPKCS8PrivateKey(keyPair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	return &workload.X509SVID{
		SpiffeId: identity, X509Svid: certificates, X509SvidKey: privateKey, Bundle: s.bundle,
	}
}
