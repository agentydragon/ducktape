package historyexport

import (
	"context"
	"errors"
	"testing"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	workloadauth "github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type handoffProbeJournal struct {
	acknowledgementOutbox
}

func (j handoffProbeJournal) ExportSnapshot(_ context.Context, sessionID string) (Snapshot, error) {
	return Snapshot{Cursor: j.cursor - 1, Description: &sampleradminpb.GetSessionResponse{
		Attached: &sessionpb.Attached{
			SessionId:         sessionID,
			ExecutionIdentity: &identitypb.Identity{Name: "test-identity", Uid: "test-uid"},
		},
	}}, nil
}

type handoffProbeIngress struct {
	ingresspb.UnimplementedSessionJournalIngressServer
	ack  *ingresspb.Acknowledgement
	done chan error
}

func (s handoffProbeIngress) Push(stream grpc.BidiStreamingServer[ingresspb.PushFrame, ingresspb.Acknowledgement]) error {
	frame, err := stream.Recv()
	if err != nil {
		return err
	}
	session := frame.GetSamplerAnnounce().GetSession()
	md, _ := metadata.FromIncomingContext(stream.Context())
	encoded := md.Get(workloadauth.DelegationMetadataKey)
	envelope := new(delegationpb.Delegation)
	if len(encoded) != 1 || proto.Unmarshal([]byte(encoded[0]), envelope) != nil ||
		!proto.Equal(envelope.GetIdentity(), session.GetExecutionIdentity()) ||
		envelope.GetSession().GetSessionId() != session.GetSessionId() {
		return status.Error(codes.PermissionDenied, "unexpected Session delegation")
	}
	if s.ack == nil {
		return status.Error(codes.PermissionDenied, "execution Identity was revoked")
	}
	if err := stream.Send(s.ack); err != nil {
		return err
	}
	if _, err := stream.Recv(); status.Code(err) != codes.Canceled {
		s.done <- errors.New("the probe uploaded events or half-closed the push")
	} else {
		s.done <- nil
	}
	return nil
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
		{"revoked Identity", nil, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := grpc.NewServer(grpc.Creds(serverCredentials))
			done := make(chan error, 1)
			ingresspb.RegisterSessionJournalIngressServer(server, handoffProbeIngress{ack: test.ack, done: done})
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
			if test.ack != nil {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("handoff stream remained open")
				}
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
