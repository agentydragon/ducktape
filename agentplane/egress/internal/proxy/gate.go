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

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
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
const deniedHeader = diagnostics.Header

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
	// authorized rechecks whether this forwarding is still allowed. Known policy is sufficient
	// for traffic already admitted. New admissions also require current watches.
	authorized func(known bool) bool
}

// gate decides one request or CONNECT and records the decision. The hop headers are this proxy's
// alone: they are removed here, before anything else reads the request, whatever is decided.
func (p *Proxy) gate(req *http.Request, client *connection, body []byte, host string, port int) outcome {
	_, supplied := req.Header[proxyAuthorization]
	req.Header.Del(proxyAuthorization)
	req.Header.Del(identity.UntrustedWorkloadTokenHeader)
	result := p.decide(req, client, supplied, body, host, port)
	if denied, ok := result.decision.(policy.Denied); ok {
		p.recordDenial(req, client, host, port, denied.Reason, result.caller)
	} else if !p.commitAdmission(req, client, host, port, result) {
		return outcome{decision: policy.Denied{Reason: decision.Unavailable}}
	}
	return result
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
	// Re-evaluation must see the original presentation, even after relay has substituted it.
	request := policy.Request{Method: req.Method, Host: host, Port: port, Headers: req.Header.Clone(), Body: body}
	if server := p.options.Policy.LocalAPIServer; server != nil {
		// All evaluations of this request must see one token, or a rotation would read as a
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
	if admitted.ProtocolRule != nil && !p.options.FeatureGates.admits(admitted.ProtocolRule, p.options.GitHubAuthorTimeout) {
		return refused(decision.ProtocolRuleForbidden)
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
	authorized := func(known bool) bool {
		var verdict policy.Decision
		if known {
			verdict = p.options.Policy.EvaluateKnown(caller, request)
		} else {
			verdict = p.options.Policy.Evaluate(caller, request)
		}
		next, ok := verdict.(policy.Allowed)
		return ok && admitted.Credential == next.Credential && admitted.CredentialUID == next.CredentialUID &&
			p.options.Upstream.AllowsPin(pin, next.ClusterInternal) &&
			reflect.DeepEqual(admitted.ProtocolRule, next.ProtocolRule) &&
			reflect.DeepEqual(admitted.GitHubGraphQL, next.GitHubGraphQL) &&
			reflect.DeepEqual(admitted.Rewrites, next.Rewrites) &&
			reflect.DeepEqual(admitted.BodyRewrite, next.BodyRewrite) &&
			reflect.DeepEqual(admitted.Impersonated, next.Impersonated)
	}
	if !p.options.Policy.Health.Available() || !authorized(false) {
		return refused(decision.Unavailable)
	}
	return outcome{decision: admitted, pin: pin, caller: who, authorized: authorized}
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
	caller, err := p.options.Authentication.Authenticate(ctx, client.peerState, supplied)
	if err != nil {
		return nil, err
	}
	// A tunnel's requests must still identify the same Pod incarnation as its CONNECT.
	if client.auth != nil {
		if caller.Subject != client.auth.subject {
			return nil, &identity.Rejection{Reason: decision.PodMismatch, Detail: "authenticated tunnel identity changed"}
		}
		return client.auth, nil
	}
	client.auth = &authenticated{subject: caller.Subject}
	return client.auth, nil
}

// policySubject is whose bindings decide: an Identity's only while the live Identity of its name
// still has the UID its credential named.
func policySubject(subject auth.IdentityPrincipal) reader.Identity {
	return reader.Identity{Name: subject.Identity.Name, UID: types.UID(subject.Identity.UID)}
}

// decisionSubject is the caller as history records it: the authenticated name and UID.
func decisionSubject(subject auth.IdentityPrincipal) decision.Subject {
	return decision.Identity{Name: subject.Identity.Name, UID: string(subject.Identity.UID)}
}

// podUID is the Pod the caller's credential was accepted for; empty for a standing workload, which
// proves none.
func podUID(subject auth.IdentityPrincipal) string { return subject.PodUID }

func (p *Proxy) recordDenial(req *http.Request, client *connection, host string, port int, reason decision.Reason, caller *authenticated) {
	p.recordDenialAt(httpPhase(req.Method), req.Method, client, host, port, reason, caller)
}

func (p *Proxy) recordDenialAt(phase decision.Phase, method string, client *connection, host string, port int, reason decision.Reason, caller *authenticated) {
	record := newDecisionRecord(p.producer, phase, method, client, host, port, caller)
	record.Outcome, record.Reason = decision.Deny, &reason
	p.options.RecordDenial(record)
}

func (p *Proxy) commitAdmission(req *http.Request, client *connection, host string, port int, result outcome) bool {
	return p.commitRecord(req.Context(), client, decisionRecord(p.producer, req, client, host, port, result))
}

func (p *Proxy) commitRecord(ctx context.Context, client *connection, record decision.Record) bool {
	if err := p.options.CommitAdmission(ctx, record); err != nil {
		// An error may mean we lost the commit acknowledgement. Do not forward or rewrite the
		// admission into a denial: the admission record may already be durable.
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	// The caller can expire or be revoked during the commit wait, even on an existing
	// client connection. Re-resolve it, then check policy after that last potential await.
	if _, err := p.authenticate(ctx, client, false); err != nil {
		// The redacted admission already exists. Refuse without a second admission.
		return false
	}
	return true
}

func httpPhase(method string) decision.Phase {
	if method == http.MethodConnect {
		return decision.Connect
	}
	return decision.HTTPRequest
}

func newDecisionRecord(producer uuid.UUID, phase decision.Phase, method string, client *connection, host string, port int, caller *authenticated) decision.Record {
	record := decision.Record{
		EventID:      uuid.New(),
		At:           time.Now(),
		ProducerID:   producer,
		ConnectionID: client.id,
		Phase:        phase,
		Method:       truncate(method, 32),
		Host:         truncate(strings.ToLower(host), 253),
		Port:         port,
	}
	if caller != nil {
		record.Subject = decisionSubject(caller.subject)
		// A standing workload's credential proves no Pod.
		if pod := podUID(caller.subject); pod != "" {
			record.SourcePodUID = &pod
		}
	}
	return record
}

func decisionRecord(producer uuid.UUID, req *http.Request, client *connection, host string, port int, result outcome) decision.Record {
	record := newDecisionRecord(producer, httpPhase(req.Method), req.Method, client, host, port, result.caller)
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
	denyWithDetail(w, reason, diagnostics.Refusal{})
}

func denyWithDetail(w http.ResponseWriter, reason decision.Reason, detail diagnostics.Refusal) {
	detail.Source = diagnostics.Egress
	detail.Reason = string(reason)
	status := http.StatusForbidden
	if reason == decision.Unavailable || reason == decision.HostUnresolved {
		status = http.StatusBadGateway
	}
	diagnostics.WriteRefusal(w, status, detail)
}
