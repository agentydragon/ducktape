package proxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/upstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// connectPassthrough authenticates the outer hop, then carries opaque service
// TLS. Only deployment-configured exact authorities enter here. The destination
// verifies the workload SVID and owns all authorization inside the connection.
func (p *Proxy) connectPassthrough(w http.ResponseWriter, request *http.Request, client *connection, host string, port int) {
	_, supplied := request.Header[proxyAuthorization]
	request.Header.Del(proxyAuthorization)
	request.Header.Del(identity.UntrustedWorkloadTokenHeader)
	// Record only routing metadata and transport errors, never request headers or contents.
	logFailure := func(stage string, caller *authenticated, err error) {
		attrs := []any{"stage", stage, "host", host, "port", port, "connection_id", client.id}
		if caller != nil {
			attrs = append(attrs, "identity", caller.subject.Identity.Name)
		}
		if err != nil {
			attrs = append(attrs, "error", err)
		}
		slog.WarnContext(request.Context(), "egress passthrough CONNECT failed", attrs...)
	}
	var detail diagnostics.Refusal
	refuse := func(reason decision.Reason, caller *authenticated) {
		p.recordDenial(request, client, host, port, reason, caller)
		denyWithDetail(w, reason, detail)
	}
	caller, err := p.authenticate(request.Context(), client, supplied)
	if err != nil {
		logFailure("authenticate", nil, nil)
		refuse(authenticationFailure(request, host, port, err), nil)
		return
	}
	if !p.options.Policy.Health.Available() {
		logFailure("policy_before_pin", caller, nil)
		setConnectDetail(&detail, diagnostics.PolicyCheck, diagnostics.Unavailable)
		refuse(decision.Unavailable, caller)
		return
	}
	pin, err := p.options.Upstream.Pin(request.Context(), host, port, true)
	switch {
	case errors.Is(err, upstream.ErrAddressForbidden):
		refuse(decision.AddressForbidden, caller)
		return
	case errors.Is(err, upstream.ErrHostUnresolved):
		logFailure("resolve_destination", caller, err)
		setConnectDetail(&detail, diagnostics.DestinationResolution, diagnostics.Unavailable)
		refuse(decision.HostUnresolved, caller)
		return
	case err != nil:
		logFailure("pin_destination", caller, err)
		setConnectDetail(&detail, diagnostics.DestinationResolution, diagnostics.Failed)
		refuse(decision.Unavailable, caller)
		return
	}
	if !p.options.Policy.Health.Available() {
		logFailure("policy_after_pin", caller, nil)
		setConnectDetail(&detail, diagnostics.PolicyCheck, diagnostics.Unavailable)
		refuse(decision.Unavailable, caller)
		return
	}
	if !p.commitAdmission(request, client, host, port, outcome{
		caller: caller, pin: pin, decision: policy.Allowed{ClusterInternal: true},
	}) {
		logFailure("commit_admission_or_recheck_identity", caller, request.Context().Err())
		setConnectDetail(&detail, diagnostics.AdmissionOrIdentityCheck, diagnostics.Unavailable)
		denyWithDetail(w, decision.Unavailable, detail)
		return
	}
	subject := policySubject(caller.subject)
	ctx, stop, trackReason := p.trackWithReason(request.Context(), func(bool) bool {
		return p.options.Policy.Rules.KnowsIdentity(subject)
	}, client.abort)
	if trackReason != "" {
		countTrackFailure(request.Context(), trackReason)
		slog.WarnContext(request.Context(), "egress passthrough CONNECT failed", "stage", "track_identity", "reason", trackReason, "host", host, "port", port, "connection_id", client.id, "identity", caller.subject.Identity.Name)
		setConnectDetail(&detail, diagnostics.IdentityCheck, diagnostics.Unavailable)
		denyWithDetail(w, decision.Unavailable, detail)
		return
	}
	defer stop()
	upstream, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(pin.Address.String(), strconv.Itoa(port)))
	if err != nil {
		logFailure("dial_destination", caller, err)
		setConnectDetail(&detail, diagnostics.DestinationConnect, connectCause(err))
		refuse(decision.Unavailable, caller)
		return
	}
	defer upstream.Close()
	if !p.options.Policy.Health.Available() {
		logFailure("policy_after_dial", caller, nil)
		setConnectDetail(&detail, diagnostics.PolicyCheck, diagnostics.Unavailable)
		refuse(decision.Unavailable, caller)
		return
	}
	if _, err := p.authenticate(ctx, client, false); err != nil {
		logFailure("authenticate_after_dial", caller, nil)
		setConnectDetail(&detail, diagnostics.IdentityCheck, diagnostics.Failed)
		refuse(authenticationFailure(request, host, port, err), nil)
		return
	}
	incoming, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		logFailure("hijack_client", caller, err)
		setConnectDetail(&detail, diagnostics.ClientHandoff, diagnostics.Failed)
		refuse(decision.Unavailable, caller)
		return
	}
	defer incoming.Close()
	if ctx.Err() != nil || !p.tunnels.add(incoming) {
		return
	}
	defer p.tunnels.remove(incoming)
	if _, err := io.WriteString(incoming, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	finished := make(chan error, 2)
	go func() { _, err := io.Copy(upstream, buffered); finished <- err }()
	go func() { _, err := io.Copy(incoming, upstream); finished <- err }()
	<-finished
	_ = incoming.Close()
	_ = upstream.Close()
	<-finished
}

func validatePassthroughTargets(targets []string) error {
	for _, target := range targets {
		host, port, err := net.SplitHostPort(target)
		portNumber, portErr := strconv.Atoi(port)
		if err != nil || host == "" || portErr != nil || portNumber < 1 || portNumber > 65535 || strings.ContainsAny(host, "* /\\\t\r\n") {
			return errors.New("TLS passthrough targets must be exact host:port authorities")
		}
	}
	return nil
}

// Only fixed categories leave the proxy; raw errors can contain internal addresses.
func setConnectDetail(detail *diagnostics.Refusal, stage, cause string) {
	detail.Stage, detail.Cause = stage, cause
}

func connectCause(err error) string {
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return diagnostics.ConnectionRefused
	case errors.Is(err, context.DeadlineExceeded):
		return diagnostics.TimedOut
	case errors.Is(err, context.Canceled):
		return diagnostics.Canceled
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH):
		return diagnostics.NetworkUnreachable
	default:
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return diagnostics.TimedOut
		}
		return diagnostics.Failed
	}
}

var (
	trackFailureOnce    sync.Once
	trackFailureCounter metric.Int64Counter
)

func countTrackFailure(ctx context.Context, reason string) {
	trackFailureOnce.Do(func() {
		var err error
		trackFailureCounter, err = otel.Meter("agentplane/egress").Int64Counter(
			"agentplane_egress_identity_tracking_failures_total", metric.WithDescription("Passthrough identity tracking failures by fixed reason"))
		if err != nil {
			slog.Warn("cannot create identity tracking failure metric", "error", err)
		}
	})
	if trackFailureCounter != nil {
		trackFailureCounter.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(attribute.String("reason", reason)))
	}
}
