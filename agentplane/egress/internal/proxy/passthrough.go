package proxy

import (
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/upstream"
)

// connectPassthrough authenticates the outer hop, then carries opaque service
// TLS. Only deployment-configured exact authorities enter here. The destination
// verifies the workload SVID and owns all authorization inside the connection.
func (p *Proxy) connectPassthrough(w http.ResponseWriter, request *http.Request, client *connection, host string, port int) {
	_, supplied := request.Header[proxyAuthorization]
	request.Header.Del(proxyAuthorization)
	request.Header.Del(identity.UntrustedWorkloadTokenHeader)
	refuse := func(reason decision.Reason, caller *authenticated) {
		p.recordDenial(request, client, host, port, reason, caller)
		deny(w, reason)
	}
	caller, err := p.authenticate(request.Context(), client, supplied)
	if err != nil {
		refuse(authenticationFailure(request, host, port, err), nil)
		return
	}
	if !p.options.Policy.Health.Available() {
		refuse(decision.Unavailable, caller)
		return
	}
	pin, err := p.options.Upstream.Pin(request.Context(), host, port, true)
	switch {
	case errors.Is(err, upstream.ErrAddressForbidden):
		refuse(decision.AddressForbidden, caller)
		return
	case errors.Is(err, upstream.ErrHostUnresolved):
		refuse(decision.HostUnresolved, caller)
		return
	case err != nil:
		refuse(decision.Unavailable, caller)
		return
	}
	if !p.options.Policy.Health.Available() {
		refuse(decision.Unavailable, caller)
		return
	}
	if !p.commitAdmission(request, client, host, port, outcome{
		caller: caller, pin: pin, decision: policy.Allowed{ClusterInternal: true},
	}) {
		deny(w, decision.Unavailable)
		return
	}
	subject := policySubject(caller.subject)
	ctx, stop, ok := p.track(request.Context(), func(bool) bool {
		return p.options.Policy.Rules.KnowsIdentity(subject)
	}, client.abort)
	if !ok {
		deny(w, decision.Unavailable)
		return
	}
	defer stop()
	upstream, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(pin.Address.String(), strconv.Itoa(port)))
	if err != nil {
		refuse(decision.Unavailable, caller)
		return
	}
	defer upstream.Close()
	if !p.options.Policy.Health.Available() {
		refuse(decision.Unavailable, caller)
		return
	}
	if _, err := p.authenticate(ctx, client, false); err != nil {
		refuse(authenticationFailure(request, host, port, err), nil)
		return
	}
	incoming, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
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
