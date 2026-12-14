package historyexport

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
)

// HTTPBodyHandoffProbe verifies the live History prefix for historical maintenance.
type HTTPBodyHandoffProbe struct {
	history *grpc.ClientConn
	timeout time.Duration
}

// OpenHTTPBodyHandoffProbe uses the serving exporter transport with an authenticated
// History Ingress peer. The receiver authorizes the sampler actor and Session delegation.
func OpenHTTPBodyHandoffProbe(target, tokenFile string, tls *peertls.ClientTLS, timeout time.Duration) (*HTTPBodyHandoffProbe, error) {
	if tls == nil || tls.ServerURI != peertls.HistoryIngressURI {
		return nil, errors.New("HTTP body handoff requires verified History ingress TLS")
	}
	if err := tls.ValidateCaller(tokenFile, peertls.CentralSamplerURI); err != nil {
		return nil, err
	}
	history, err := dialHistory(target, tokenFile, tls, timeout)
	if err != nil {
		return nil, err
	}
	return &HTTPBodyHandoffProbe{history: history, timeout: timeout}, nil
}

func (p *HTTPBodyHandoffProbe) Close() error { return p.history.Close() }

func (p *HTTPBodyHandoffProbe) Cursor(ctx context.Context, journal samplerJournal, sessionID string) (uint64, error) {
	callCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	return confirmHTTPBodyHandoff(callCtx, p.history, journal, sessionID)
}

func confirmHTTPBodyHandoff(ctx context.Context, history grpc.ClientConnInterface, journal samplerJournal, sessionID string) (uint64, error) {
	session, err := journal.ExportSnapshot(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	if session.Description.GetAttached().GetSessionId() != sessionID {
		return 0, errors.New("sampler export snapshot names a different Session")
	}
	// The initial ACK covers the receiver's already durable prefix. Cancel the
	// stream after reading it, before sending any entries or half-closing to commit
	// a metadata-only snapshot. The normal exporter owns all local side effects.
	_, ack, err := announceSampler(ctx, history, session)
	if err != nil {
		return 0, err
	}
	if err := validateAcknowledgement(ctx, journal, sessionID, ack, 0, session.Cursor); err != nil {
		return 0, err
	}
	if !ack.GetHttpBodyHandoff() {
		return 0, errors.New("History does not support HTTP body handoff")
	}
	return ack.GetCursor(), nil
}
