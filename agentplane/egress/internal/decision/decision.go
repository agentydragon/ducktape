// Package decision is the vocabulary of one egress admission: why it was refused, and the record
// of it that history stores and the admin API serves. Names and metadata only, never values.
package decision

import (
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/google/uuid"
)

// Reason is the machine-readable half of every refusal, as the `x-agentplane-egress` header
// carries it and as history stores it.
type Reason string

const (
	TokenMissing                       Reason = "token-missing"
	TokenRejected                      Reason = "token-rejected"
	PodMismatch                        Reason = "pod-mismatch"
	NoBinding                          Reason = "no-binding"
	NoRule                             Reason = "no-rule"
	InvalidBody                        Reason = "invalid-body"
	ProtocolRuleForbidden              Reason = "protocol-rule-forbidden"
	ProtocolContentEncodingUnsupported Reason = "protocol-content-encoding-unsupported"
	GitPushInvalidCommands             Reason = "git-push-invalid-commands"
	GitPushUnsupportedCapability       Reason = "git-push-unsupported-capability"
	GitPushRefNotAllowed               Reason = "git-push-ref-not-allowed"
	GitPushOperationNotAllowed         Reason = "git-push-operation-not-allowed"
	GitPushFastForwardUnverified       Reason = "git-push-fast-forward-unverified"
	PlaceholderUnresolved              Reason = "placeholder-unresolved"
	CredentialUnavailable              Reason = "credential-unavailable"
	// ImpersonationForbidden is a request decided by a kubernetesServiceAccount credential that
	// carried impersonation headers of its own.
	ImpersonationForbidden Reason = "impersonation-forbidden"
	AddressForbidden       Reason = "address-forbidden"
	HostUnresolved         Reason = diagnostics.HostUnresolved
	Unavailable            Reason = diagnostics.Unavailable
)

type Outcome string

const (
	Allow Outcome = "allow"
	Deny  Outcome = "deny"
)

type Phase string

const (
	Connect         Phase = "connect"
	HTTPRequest     Phase = "http_request"
	PostgresStartup Phase = "postgres_startup"
)

// Subject is who a request authenticated as: a ServiceAccount or an Identity.
type Subject interface{ isSubject() }

// ServiceAccount is a namespaced ServiceAccount: one a request authenticated as, or one the proxy
// impersonated for it.
type ServiceAccount struct {
	Namespace string
	Name      string
}

// Identity records the authenticated incarnation. An empty UID denotes a legacy
// record or a filter requesting every incarnation of the name.
type Identity struct {
	Name string
	UID  string
}

func (ServiceAccount) isSubject() {}
func (Identity) isSubject()       {}

// Record is one admission as the proxy logs and persists it, and as the admin API serves it. It is
// admission metadata captured before forwarding, never evidence that the upstream completed. Paths
// are deliberately absent: arbitrary path segments can contain secrets.
type Record struct {
	EventID uuid.UUID
	At      time.Time
	// ProducerID tells replicas apart; no Agentplane reader uses it.
	ProducerID uuid.UUID
	// Subject is nil on a refusal that never authenticated.
	Subject Subject
	// SourcePodUID and ConnectionID tell Pods and connections apart for operators querying the table.
	SourcePodUID *string
	ConnectionID string
	Phase        Phase
	Method       string
	Host         string
	Port         int
	Outcome      Outcome
	// Reason is set on a deny.
	Reason *Reason
	// Binding, Policy and Rule name the rule that admitted the request.
	Binding *string
	Policy  *string
	Rule    *int
	// Substituted is whether a credential replaced a placeholder.
	Substituted bool
	// Impersonated is the ServiceAccount the proxy acted as on the API server, beside its own
	// identity, which the API server records as the original user.
	Impersonated *ServiceAccount
	// Address is the address the host was pinned to, when admitted.
	Address *string
}

// LogValue logs the fields an operator reads in a log line; the pointer fields would print as
// addresses.
func (r Record) LogValue() slog.Value {
	attrs := []slog.Attr{
		slog.String("outcome", string(r.Outcome)), slog.String("method", r.Method),
		slog.String("host", r.Host), slog.Int("port", r.Port),
	}
	if r.Reason != nil {
		attrs = append(attrs, slog.String("reason", string(*r.Reason)))
	}
	switch subject := r.Subject.(type) {
	case ServiceAccount:
		attrs = append(attrs, slog.String("subject_kind", "ServiceAccount"),
			slog.String("subject_namespace", subject.Namespace), slog.String("subject_name", subject.Name))
	case Identity:
		attrs = append(attrs, slog.String("subject_kind", "Identity"), slog.String("subject_name", subject.Name), slog.String("subject_uid", subject.UID))
	}
	if r.Impersonated != nil {
		attrs = append(attrs, slog.String("impersonated", r.Impersonated.Namespace+"/"+r.Impersonated.Name))
	}
	return slog.GroupValue(attrs...)
}
