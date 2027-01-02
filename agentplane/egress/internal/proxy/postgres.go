package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/pgwire"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/tunnelconn"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/upstream"
	"github.com/jackc/pgx/v5/pgproto3"
)

// The sidecar uses this reserved CONNECT only to carry the PostgreSQL protocol to central egress.
// It is never dialed as a network destination.
const postgresTunnelAuthority = "postgres.agentplane.invalid:5432"

// PostgresCancellation routes opaque session handles across proxy replicas.
type PostgresCancellation interface {
	Register(name, uid string, cancel func(context.Context)) (uint32, uint32, func(), error)
	Cancel(context.Context, string, string, uint32, uint32) error
}

func (p *Proxy) connectPostgres(w http.ResponseWriter, req *http.Request, client *connection) {
	defer p.postgresFlights.begin()()
	_, supplied := req.Header[proxyAuthorization]
	req.Header.Del(proxyAuthorization)
	req.Header.Del(identity.UntrustedWorkloadTokenHeader)
	caller, err := p.authenticate(req.Context(), client, supplied)
	if err != nil {
		reason := authenticationFailure(req, "postgres.agentplane.invalid", 5432, err)
		p.recordDenial(req, client, "postgres.agentplane.invalid", 5432, reason, nil)
		deny(w, reason)
		return
	}
	if p.options.PostgresCancels == nil {
		p.recordDenial(req, client, "postgres.agentplane.invalid", 5432, decision.Unavailable, caller)
		deny(w, decision.Unavailable)
		return
	}
	// The CONNECT payload can be either a startup packet or a CancelRequest. Let the
	// authenticated tunnel through so a CancelRequest can reach its live session during a
	// policy-watch outage; authorizePostgres still gates every new startup on healthy policy.
	// This commits the authenticated protocol tunnel, not an upstream connection. The requested
	// destination and its credential are checked and committed separately after PostgreSQL startup.
	record := newDecisionRecord(p.producer, decision.Connect, http.MethodConnect, client, "postgres.agentplane.invalid", 5432, caller)
	record.Outcome = decision.Allow
	if !p.commitRecord(req.Context(), client, record) {
		deny(w, decision.Unavailable)
		return
	}
	conn, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "CONNECT needs HTTP/1.1", http.StatusHTTPVersionNotSupported)
		return
	}
	defer conn.Close()
	if !p.postgresTunnels.add(client.conn) {
		return
	}
	defer p.postgresTunnels.remove(client.conn)
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	transport := &tunnelconn.Buffered{Conn: conn, Reader: buffered.Reader}
	err = pgwire.ServeConn(req.Context(), transport, func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		if hello.ServerName == "" {
			return nil, errors.New("PostgreSQL requires an SNI hostname")
		}
		return p.leaves.issue(hello.ServerName)
	},
		func(ctx context.Context, input pgwire.ClientIdentity) (*pgwire.Upstream, error) {
			return p.authorizePostgres(ctx, client, caller, input)
		},
		func(ctx context.Context, request pgwire.CancelRequest) error {
			if _, err := p.authenticate(ctx, client, false); err != nil {
				return errors.New("cancellation is unavailable")
			}
			return p.options.PostgresCancels.Cancel(ctx, caller.subject.Identity.Name, caller.subject.Identity.UID, request.ProcessID, request.SecretKey)
		},
		pgwire.Options{HandshakeTimeout: p.options.PostgresSetupTimeout},
	)
	if err != nil {
		// The wire handler returns fixed, sanitized errors, never startup values or secrets.
		slog.Debug("PostgreSQL connection ended", "reason", err)
	}
}

func (p *Proxy) authorizePostgres(ctx context.Context, client *connection, caller *authenticated, input pgwire.ClientIdentity) (*pgwire.Upstream, error) {
	if _, err := p.authenticate(ctx, client, false); err != nil || !p.options.Policy.Health.Available() {
		return nil, errors.New("PostgreSQL authorization unavailable")
	}
	subject := policySubject(caller.subject)
	request := policy.PostgresRequest{Host: input.TLSName, Username: input.User, Database: input.Database}
	admission, reason := p.options.Policy.EvaluatePostgres(subject, request, false)
	if reason != "" {
		p.recordDenialAt(decision.PostgresStartup, "POSTGRES", client, input.TLSName, 0, reason, caller)
		code := pgwire.DenyNotAuthorized
		if reason == decision.NoRule {
			code = pgwire.DenyNoRule
		} else if reason == decision.CredentialUnavailable {
			code = pgwire.DenyCredentialUnavailable
		}
		return nil, &pgwire.AuthorizationDenied{Reason: code}
	}
	pin, err := p.options.Upstream.Pin(ctx, input.TLSName, admission.Port, admission.ClusterInternal)
	if err != nil {
		reason := decision.Unavailable
		if errors.Is(err, upstream.ErrAddressForbidden) {
			reason = decision.AddressForbidden
		} else if errors.Is(err, upstream.ErrHostUnresolved) {
			reason = decision.HostUnresolved
		}
		p.recordDenialAt(decision.PostgresStartup, "POSTGRES", client, input.TLSName, admission.Port, reason, caller)
		return nil, errors.New("PostgreSQL destination unavailable")
	}
	authorized := func(known bool) bool {
		next, reason := p.options.Policy.EvaluatePostgres(subject, request, known)
		return reason == "" && next.Credential == admission.Credential && next.CredentialUID == admission.CredentialUID &&
			next.Password == admission.Password &&
			next.Placeholder == admission.Placeholder && next.Port == admission.Port &&
			p.options.Upstream.AllowsPin(pin, next.ClusterInternal)
	}
	if !p.options.Policy.Health.Available() || !authorized(false) {
		return nil, errors.New("PostgreSQL authorization changed")
	}
	up := &pgwire.Upstream{
		Host: input.TLSName, Port: uint16(admission.Port), PinnedIP: net.IP(pin.Address.AsSlice()),
		Password: admission.Password, ClientPassword: admission.Placeholder,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: input.TLSName, RootCAs: p.options.UpstreamRoots},
		OnAuthenticationFailure: func() {
			p.recordDenialAt(decision.PostgresStartup, "POSTGRES", client, input.TLSName, admission.Port, decision.PlaceholderUnresolved, caller)
		},
	}
	up.AfterAuthentication = func(setupCtx, sessionCtx context.Context) (pgwire.SessionLease, error) {
		address := pin.Address.String()
		record := newDecisionRecord(p.producer, decision.PostgresStartup, "POSTGRES", client, input.TLSName, admission.Port, caller)
		record.Outcome, record.Binding, record.Policy, record.Rule = decision.Allow, &admission.Binding, &admission.Policy, &admission.Rule
		record.Substituted, record.Address = true, &address
		if !p.commitRecord(setupCtx, client, record) {
			return pgwire.SessionLease{}, errors.New("PostgreSQL admission unavailable")
		}
		active, stop, ok := p.track(sessionCtx, authorized, client.abort)
		if !ok {
			return pgwire.SessionLease{}, errors.New("PostgreSQL authorization changed")
		}
		return pgwire.SessionLease{Context: active, Close: stop}, nil
	}
	up.RegisterCancel = func(sessionCtx context.Context, pid uint32, secret []byte) (uint32, uint32, func(), error) {
		return p.options.PostgresCancels.Register(caller.subject.Identity.Name, caller.subject.Identity.UID, func(cancelCtx context.Context) {
			// p.track owns revocation and cancels sessionCtx when the session stops being
			// authorized. Recheck known policy as well, so a locally observed revocation wins
			// even before the tracker processes its change notification. During a watch outage,
			// KnownGrants preserves the session's last observed grant and its local expiries.
			if sessionCtx.Err() == nil && authorized(true) {
				_ = p.sendPostgresCancel(cancelCtx, pin, input.TLSName, pid, secret)
			}
		})
	}
	return up, nil
}

// sendPostgresCancel sends the real cancellation key only to the original pinned upstream, over
// a newly verified TLS connection. The client is given a different opaque handle.
func (p *Proxy) sendPostgresCancel(ctx context.Context, pin upstream.Pin, host string, pid uint32, secret []byte) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(pin.Address.String(), strconv.Itoa(pin.Port)))
	if err != nil {
		return err
	}
	defer conn.Close()
	stopCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopCancel()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return err
		}
	}
	ssl, err := (&pgproto3.SSLRequest{}).Encode(nil)
	if err != nil {
		return err
	}
	if _, err := conn.Write(ssl); err != nil {
		return err
	}
	var response [1]byte
	if _, err := io.ReadFull(conn, response[:]); err != nil || response[0] != 'S' {
		return errors.New("PostgreSQL cancellation TLS unavailable")
	}
	secured := tls.Client(conn, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.options.UpstreamRoots, ServerName: host})
	if err := secured.HandshakeContext(ctx); err != nil {
		return err
	}
	request, err := (&pgproto3.CancelRequest{ProcessID: pid, SecretKey: secret}).Encode(nil)
	if err != nil {
		return err
	}
	_, err = secured.Write(request)
	return err
}
