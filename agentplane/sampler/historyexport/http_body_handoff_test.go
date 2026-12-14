package historyexport

import (
	"context"
	"testing"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	workloadauth "github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type handoffProbeJournal struct {
	acknowledgementOutbox
}

func (j handoffProbeJournal) ExportSnapshot(_ context.Context, sessionID string) (Snapshot, error) {
	return Snapshot{SourceID: "test-source", Cursor: j.cursor - 1, Description: &sampleradminpb.GetSessionResponse{
		Executor: &identitypb.SandboxDestination{Target: &identitypb.EnvironmentTarget{Namespace: "test", Name: "executor", Uid: "test-executor"}},
		Attached: &sessionpb.Attached{
			SessionId:         sessionID,
			ExecutionIdentity: &identitypb.Identity{Name: "test-identity", Uid: "test-uid"},
		},
	}}, nil
}

type handoffProbeIngress struct {
	ingresspb.UnimplementedHTTPBodyMaintenanceServer
	ack *ingresspb.Acknowledgement
}

func (s handoffProbeIngress) GetHTTPBodyHandoff(ctx context.Context, req *ingresspb.GetHTTPBodyHandoffRequest) (*ingresspb.GetHTTPBodyHandoffResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get(workloadauth.DelegationMetadataKey)) != 0 || len(md.Get("authorization")) != 0 ||
		req.GetSessionId() != "8757a27d-7c27-4375-9d16-6cfbf5459c8b" || req.GetSourceId() != "test-source" ||
		req.GetExecutionIdentity().GetUid() != "test-uid" || req.GetExecutor().GetUid() != "test-executor" {
		return nil, status.Error(codes.PermissionDenied, "unexpected credentials or journal binding")
	}
	if s.ack == nil {
		return nil, status.Error(codes.PermissionDenied, "unknown journal")
	}
	return &ingresspb.GetHTTPBodyHandoffResponse{Acknowledgement: s.ack}, nil
}

func TestHTTPBodyHandoffProbeRequiresAValidLiveAckAndSendsNoEvents(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	serverCredentials, err := ca.Issue(t, peertls.HistoryIngressURI).ServerCredentials(peertls.CentralSamplerURI)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS := ca.IssueClientTLS(t, peertls.CentralSamplerURI, peertls.HistoryIngressURI)
	journal := handoffProbeJournal{acknowledgementOutbox{cursor: 8}}
	for _, test := range []struct {
		name string
		ack  *ingresspb.Acknowledgement
		want uint64
		fail bool
	}{
		{"behind", &ingresspb.Acknowledgement{Cursor: 3, HttpBodyHandoff: true}, 3, false},
		{"newer than snapshot", &ingresspb.Acknowledgement{Cursor: 8, HttpBodyHandoff: true}, 8, false},
		{"beyond current cursor", &ingresspb.Acknowledgement{Cursor: 9, HttpBodyHandoff: true}, 0, true},
		{"sealed", &ingresspb.Acknowledgement{Cursor: 5, Sealed: true, HttpBodyHandoff: true}, 0, true},
		{"legacy receiver", &ingresspb.Acknowledgement{Cursor: 7}, 0, true},
		{"missing journal", nil, 0, true},
		{"old server", nil, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := grpc.NewServer(grpc.Creds(serverCredentials))
			if test.name != "old server" {
				ingresspb.RegisterHTTPBodyMaintenanceServer(server, handoffProbeIngress{ack: test.ack})
			}
			target := grpcserver.Serve(t, server)
			probe, err := OpenHTTPBodyHandoffProbe(target, "", clientTLS, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = probe.Close() })
			got, err := probe.Cursor(t.Context(), journal, "8757a27d-7c27-4375-9d16-6cfbf5459c8b")
			if (err != nil) != test.fail || got != test.want {
				t.Fatalf("handoff cursor=%d, err=%v, want cursor=%d, fail=%v", got, err, test.want, test.fail)
			}
		})
	}
	if _, err := OpenHTTPBodyHandoffProbe("no-dial", "token", nil, time.Second); err == nil {
		t.Fatal("accepted a plaintext handoff destination")
	}
	wrongActor := ca.IssueClientTLS(t, peertls.AppURI, peertls.HistoryIngressURI)
	if _, err := OpenHTTPBodyHandoffProbe("no-dial", "", wrongActor, time.Second); err == nil {
		t.Fatal("accepted another service actor as central sampler")
	}
}
