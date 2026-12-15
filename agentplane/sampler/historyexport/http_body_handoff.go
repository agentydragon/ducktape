package historyexport

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
)

// HTTPBodyHandoffProbe verifies the live History prefix for historical maintenance.
type HTTPBodyHandoffProbe struct {
	history *grpc.ClientConn
	timeout time.Duration
}

// OpenJournalMaintenanceConn dials History ingress as the Sampler service. Journal
// maintenance authenticates the service directly even after the execution Identity retires.
func OpenJournalMaintenanceConn(target, tokenFile string, tls *peertls.ClientTLS, timeout time.Duration) (*grpc.ClientConn, error) {
	if !tls.UsesSVID() {
		return nil, errors.New("journal maintenance requires the Sampler service SVID")
	}
	return dialHistoryIngress(target, tokenFile, tls, timeout)
}

func dialHistoryIngress(target, tokenFile string, tls *peertls.ClientTLS, timeout time.Duration) (*grpc.ClientConn, error) {
	if tls == nil || tls.ServerURI != peertls.HistoryIngressURI {
		return nil, errors.New("journal maintenance requires verified History ingress TLS")
	}
	if err := tls.ValidateCaller(tokenFile, peertls.CentralSamplerURI); err != nil {
		return nil, err
	}
	return bearer.Dial(target, tokenFile, timeout, tls)
}

func OpenHTTPBodyHandoffProbe(target, tokenFile string, tls *peertls.ClientTLS, timeout time.Duration) (*HTTPBodyHandoffProbe, error) {
	history, err := dialHistoryIngress(target, tokenFile, tls, timeout)
	if err != nil {
		return nil, err
	}
	return &HTTPBodyHandoffProbe{history: history, timeout: timeout}, nil
}

func (p *HTTPBodyHandoffProbe) Close() error { return p.history.Close() }

func (p *HTTPBodyHandoffProbe) Cursor(ctx context.Context, journal samplerJournal, sessionID string) (uint64, error) {
	callCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	session, err := journal.ExportSnapshot(callCtx, sessionID)
	if err != nil {
		return 0, err
	}
	attached := session.Description.GetAttached()
	if attached.GetSessionId() != sessionID {
		return 0, errors.New("sampler export snapshot names a different Session")
	}
	response, err := ingresspb.NewHTTPBodyMaintenanceClient(p.history).GetHTTPBodyHandoff(callCtx, &ingresspb.GetHTTPBodyHandoffRequest{
		SessionId: sessionID, SourceId: session.SourceID, ExecutionIdentity: attached.GetExecutionIdentity(),
		Executor: session.Description.GetExecutor().GetTarget(),
	})
	if err != nil {
		return 0, err
	}
	ack := response.GetAcknowledgement()
	if !ack.GetHttpBodyHandoff() {
		return 0, errors.New("History does not support HTTP body handoff")
	}
	if err := validateAcknowledgement(callCtx, journal, sessionID, ack, 0, session.Cursor); err != nil {
		return 0, err
	}
	return ack.GetCursor(), nil
}
