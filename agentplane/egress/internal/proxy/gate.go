package proxy

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/upstream"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/types"
)

const proxyAuthorization = "Proxy-Authorization"

// deniedHeader carries the machine-readable reason of a refusal.
const deniedHeader = "x-agentplane-egress"

// authenticated is the SVID a connection proved.
type authenticated struct {
	subject auth.IdentityPrincipal
}

func (authenticated) String() string   { return "authenticated{redacted}" }
func (authenticated) GoString() string { return "authenticated{redacted}" }

// outcome is a decision with what the record of it needs.
type outcome struct {
	decision policy.Decision
	pin      upstream.Pin
	// caller is nil on a refusal that never authenticated.
	caller *authenticated
	// current rechecks policy after asynchronous work on an allowed decision.
	current func() bool
}

// gate decides one request or CONNECT and records the decision. The hop headers are this proxy's
// alone: they are removed here, before anything else reads the request, whatever is decided.
func (p *Proxy) gate(req *http.Request, client *connection, body []byte, host string, port int) (policy.Decision, upstream.Pin) {
	_, supplied := req.Header[proxyAuthorization]
	req.Header.Del(proxyAuthorization)
	req.Header.Del(identity.UntrustedWorkloadTokenHeader)
	result := p.decide(req, client, supplied, body, host, port)
	if denied, ok := result.decision.(policy.Denied); ok {
		p.recordDenial(req, client, host, port, denied.Reason, result.caller)
	} else if !p.commitAdmission(req, client, host, port, result) {
		return policy.Denied{Reason: decision.Unavailable}, upstream.Pin{}
	}
	return result.decision, result.pin
}

func (p *Proxy) decide(
	req *http.Request, client *connection, supplied bool, body []byte, host string, port int,
) outcome {
	ctx := req.Context()
	who, err := p.authenticate(ctx, client, supplied)
	if err != nil {
		return outcome{decision: policy.Denied{Reason: authenticationFailure(req, host, port, err)}}
	}
	refused := func(reason decision.Reason) outcome {
		return outcome{decision: policy.Denied{Reason: reason}, caller: who}
	}
	if !p.options.Policy.Health.Available() {
		return refused(decision.Unavailable)
	}
	caller := policySubject(who.subject)
	request := policy.Request{Method: req.Method, Host: host, Port: port, Headers: req.Header, Body: body}
	if server := p.options.Policy.LocalAPIServer; server != nil {
		// Both evaluations below must see one token, or a rotation between them would read as a
		// change of decision. Read lazily: most requests never substitute it.
		request.APIServerToken = sync.OnceValues(server.Token)
	}
	if req.Method != http.MethodConnect {
		request.Path = req.URL.RequestURI()
		// relay dials https with UpstreamRoots verification; nothing else is TLS to the upstream.
		request.TLS = req.URL.Scheme == "https"
	}
	first := p.options.Policy.Evaluate(caller, request)
	admitted, ok := first.(policy.Allowed)
	if !ok {
		return outcome{decision: first, caller: who}
	}
	pin, err := p.options.Upstream.Pin(ctx, host, port, admitted.ClusterInternal)
	switch {
	case errors.Is(err, upstream.ErrAddressForbidden):
		slog.Info("upstream refused", "method", req.Method, "host", host, "port", port, "error", err)
		return refused(decision.AddressForbidden)
	case errors.Is(err, upstream.ErrHostUnresolved):
		slog.Info("upstream refused", "method", req.Method, "host", host, "port", port, "error", err)
		return refused(decision.HostUnresolved)
	case err != nil:
		slog.Warn("address check failed; refusing", "method", req.Method, "host", host, "port", port, "error", err)
		return refused(decision.Unavailable)
	}
	// DNS and the admission commit both await I/O. Recheck after each wait so a policy
	// revocation, expiry or watch failure during admission cannot authorize the dial.
	current := func() bool {
		return p.options.Policy.Health.Available() && reflect.DeepEqual(p.options.Policy.Evaluate(caller, request), first)
	}
	if !current() {
		return refused(decision.Unavailable)
	}
	return outcome{decision: admitted, pin: pin, caller: who, current: current}
}

func authenticationFailure(req *http.Request, host string, port int, err error) decision.Reason {
	var rejection *identity.Rejection
	if errors.As(err, &rejection) {
		slog.Info("identity rejected", "method", req.Method, "host", host, "port", port, "reason", rejection.Reason,
			"detail", rejection.Detail)
		return rejection.Reason
	}
	slog.Warn("authentication failed; refusing", "method", req.Method, "host", host, "port", port, "error", err)
	return decision.Unavailable
}

// authenticate re-resolves the connection's SVID on every request. `supplied` is a
// Proxy-Authorization header on the request, which this listener refuses rather than ignores.
func (p *Proxy) authenticate(ctx context.Context, client *connection, supplied bool) (*authenticated, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	previous := client.auth
	caller, err := p.options.Authentication.Authenticate(ctx, client.peerState, supplied)
	if err != nil {
		client.auth = nil
		return nil, err
	}
	// A tunnel's requests must still identify the same Pod incarnation as its CONNECT.
	if previous != nil && caller.Subject != previous.subject {
		client.auth = nil
		return nil, &identity.Rejection{Reason: decision.PodMismatch, Detail: "authenticated tunnel identity changed"}
	}
	client.auth = &authenticated{subject: caller.Subject}
	return client.auth, nil
}

// policySubject is whose bindings decide: an Identity's only while the live Identity of its name
// still has the UID its credential named.
func policySubject(subject auth.IdentityPrincipal) reader.Subject {
	return reader.Identity{Name: subject.Identity.Name, UID: types.UID(subject.Identity.UID)}
}

// decisionSubject is the caller as history records it: by name, without an Identity's UID.
func decisionSubject(subject auth.IdentityPrincipal) decision.Subject {
	return decision.Identity{Name: subject.Identity.Name}
}

// podUID is the Pod the caller's credential was accepted for; empty for a standing workload, which
// proves none.
func podUID(subject auth.IdentityPrincipal) string { return subject.PodUID }

func (p *Proxy) recordDenial(req *http.Request, client *connection, host string, port int, reason decision.Reason, caller *authenticated) {
	p.options.RecordDenial(decisionRecord(p.producer, req, client, host, port, outcome{
		decision: policy.Denied{Reason: reason}, caller: caller,
	}))
}

func (p *Proxy) commitAdmission(req *http.Request, client *connection, host string, port int, result outcome) bool {
	if err := p.options.CommitAdmission(req.Context(), decisionRecord(p.producer, req, client, host, port, result)); err != nil {
		// An error may mean we lost the commit acknowledgement. Do not forward or rewrite the
		// admission into a denial: the admission record may already be durable.
		return false
	}
	if req.Context().Err() != nil {
		return false
	}
	// The caller can expire or be revoked during the commit wait, even on an existing
	// client connection. Re-resolve it, then check policy after that last potential await.
	if _, err := p.authenticate(req.Context(), client, false); err != nil {
		// The redacted admission already exists. Refuse without a second admission.
		return false
	}
	return result.current()
}

func decisionRecord(producer uuid.UUID, req *http.Request, client *connection, host string, port int, result outcome) decision.Record {
	record := decision.Record{
		EventID:      uuid.New(),
		At:           time.Now(),
		ProducerID:   producer,
		ConnectionID: client.id,
		Phase:        decision.HTTPRequest,
		Method:       truncate(req.Method, 32),
		Host:         truncate(strings.ToLower(host), 253),
		Port:         port,
	}
	if req.Method == http.MethodConnect {
		record.Phase = decision.Connect
	}
	if result.caller != nil {
		record.Subject = decisionSubject(result.caller.subject)
		// A standing workload's credential proves no Pod.
		if pod := podUID(result.caller.subject); pod != "" {
			record.SourcePodUID = &pod
		}
	}
	switch d := result.decision.(type) {
	case policy.Allowed:
		address := result.pin.Address.String()
		record.Outcome, record.Binding, record.Policy, record.Rule = decision.Allow, &d.Binding, &d.Policy, &d.Rule
		record.Substituted = len(d.Rewrites) > 0 || d.BodyRewrite != nil
		if d.Impersonated != nil {
			record.Impersonated = &decision.ServiceAccount{Namespace: d.Impersonated.Namespace, Name: d.Impersonated.Name}
		}
		record.Address = &address
	case policy.Denied:
		record.Outcome, record.Reason = decision.Deny, &d.Reason
	}
	return record
}

// truncate keeps what fits the history columns, by characters.
func truncate(s string, limit int) string {
	if runes := []rune(s); len(runes) > limit {
		return string(runes[:limit])
	}
	return s
}

// deny refuses with the reason in a header. A request that could not be decided, or whose host did
// not resolve, is the proxy's failure to reach a verdict rather than the client's to be refused.
func deny(w http.ResponseWriter, reason decision.Reason) {
	w.Header().Set(deniedHeader, "denied; reason="+string(reason))
	status := http.StatusForbidden
	if reason == decision.Unavailable || reason == decision.HostUnresolved {
		status = http.StatusBadGateway
	}
	w.WriteHeader(status)
}
