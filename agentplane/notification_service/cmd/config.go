package main

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/settings"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
)

const settingPrefix = "AGENTPLANE_NOTIFICATIONS_"

// config is the Notification Service's deployment contract. Static settings come only from the YAML file named by
// AGENTPLANE_NOTIFICATIONS_CONFIG_FILE. The database URL, GitHub private key and webhook secret are narrow runtime
// Secret inputs read explicitly from their existing environment keys after static settings are decoded.
type config struct {
	DatabaseURL string `mapstructure:"-"`
	// Namespace is the workload credential, Identity and destination Sandbox namespace.
	Namespace string `mapstructure:"namespace"`
	// OperatorReaderServices are exact service SVIDs admitted to the same read-only diagnostic methods.
	OperatorReaderServices []string                 `mapstructure:"operator_reader_services"`
	Quotas                 subscriptionstore.Quotas `mapstructure:"quotas"`
	Actions                actionPeer               `mapstructure:"actions"`
	SessionDispatcher      peer                     `mapstructure:"session_dispatcher"`
	// Retention can be configured even when the source is disabled.
	GitHub githubConfig `mapstructure:"github"`
	// RequestTimeoutSeconds bounds a call's backend work and each write to a watch stream.
	RequestTimeoutSeconds float64 `mapstructure:"request_timeout_s"`
	Host                  string  `mapstructure:"host"`
	// HTTPPort is reserved for the signed GitHub webhook.
	HTTPPort int             `mapstructure:"http_port"`
	RPC      listener.Config `mapstructure:"rpc"`
	// PolicyService is where every Identity reader learns the live Identities.
	PolicyService identitycache.Peer `mapstructure:"policy_service"`
}

// peer is another Agentplane service the service calls over gRPC as a workload.
type peer struct {
	TLS *peertls.ClientTLS `mapstructure:"tls"`
	// Target is the gRPC `host:port`.
	Target string `mapstructure:"target"`
	// TokenFile is the projected token used when TLS does not present a client SVID.
	TokenFile             string  `mapstructure:"token_file"`
	RequestTimeoutSeconds float64 `mapstructure:"request_timeout_s"`
}

// actionPeer retains the deployment's HTTP(S) URL key while composing the Action Service's gRPC transport.
type actionPeer struct {
	TLS *peertls.ClientTLS `mapstructure:"tls"`
	URL string             `mapstructure:"url"`
	// TokenFile is the projected token used when TLS does not present a client SVID.
	TokenFile             string  `mapstructure:"token_file"`
	RequestTimeoutSeconds float64 `mapstructure:"request_timeout_s"`
}

type actionGRPCEndpoint struct {
	target        string
	tlsServerName string
}

func (p actionPeer) grpcEndpoint() (actionGRPCEndpoint, error) {
	parsed, err := url.Parse(p.URL)
	if err != nil {
		return actionGRPCEndpoint{}, errors.New("actions.url must be an http or https origin without credentials, path, query or fragment")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.Opaque != "" || (parsed.Path != "" && parsed.Path != "/") || parsed.RawPath != "" ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" ||
		strings.ContainsAny(p.URL, "?#") || strings.HasSuffix(parsed.Host, ":") {
		return actionGRPCEndpoint{}, errors.New("actions.url must be an http or https origin without credentials, path, query or fragment")
	}
	port := parsed.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	} else {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return actionGRPCEndpoint{}, errors.New("actions.url has an invalid port")
		}
		port = strconv.Itoa(number)
	}
	endpoint := actionGRPCEndpoint{target: net.JoinHostPort(parsed.Hostname(), port)}
	if scheme == "https" {
		endpoint.tlsServerName = parsed.Hostname()
	}
	return endpoint, nil
}

type githubConfig struct {
	settings.Settings `mapstructure:",squash"`
	Retention         settings.Retention `mapstructure:",squash"`
}

func defaultConfig() config {
	return config{
		Quotas: subscriptionstore.Quotas{
			SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64,
		},
		Actions:               actionPeer{RequestTimeoutSeconds: 5},
		SessionDispatcher:     peer{RequestTimeoutSeconds: 15},
		GitHub:                githubConfig{Settings: settings.DefaultSettings(), Retention: settings.DefaultRetention()},
		RequestTimeoutSeconds: 15,
		Host:                  "0.0.0.0",
		RPC:                   listener.Config{ListenAddress: "0.0.0.0:8080"},
		HTTPPort:              8081,
	}
}

func loadConfig() (config, error) {
	path := strings.TrimSpace(os.Getenv(settingPrefix + "CONFIG_FILE"))
	if path == "" {
		return config{}, errors.New("Notification Service settings file path is required")
	}
	c := defaultConfig()
	raw, err := configfile.DecodeMapstructureFile(path, &c, configfile.MapstructureOptions{})
	if err != nil {
		return config{}, configfile.RedactMapstructureError("Notification Service", err)
	}
	if raw == nil {
		return config{}, errors.New("Notification Service settings file must contain a YAML mapping")
	}

	// Preserve the default on omission; explicit YAML null retains indefinitely.
	github, _ := raw["github"].(map[string]any)
	if value, exists := github["fact_retention_hours"]; exists && value == nil {
		c.GitHub.Retention.Hours = nil
	}
	if value, exists := github["raw_body_retention_hours"]; exists && value == nil {
		c.GitHub.Retention.PayloadHours = nil
	}
	// Only these runtime credentials are read from environment variables; static settings never consult the process environment.
	if err := c.applyRenamedQuotaKeys(raw); err != nil {
		return config{}, err
	}
	c.DatabaseURL = os.Getenv(settingPrefix + "DATABASE_URL")
	c.GitHub.PrivateKey = os.Getenv(settingPrefix + "GITHUB__PRIVATE_KEY")
	c.GitHub.WebhookSecret = os.Getenv(settingPrefix + "GITHUB__WEBHOOK_SECRET")
	if err := c.validate(); err != nil {
		return config{}, err
	}
	return c, nil
}

// applyRenamedQuotaKeys moves a quota set under its previous key name onto the current one. A ConfigMap rendered
// for the previous release sets only the old names; setting both names for one limit is refused.
//
// CLEANUP(added 2026-11-30): Remove with the old-key fields of subscriptionstore.Quotas.
func (c *config) applyRenamedQuotaKeys(raw map[string]any) error {
	set, _ := raw["quotas"].(map[string]any)
	for _, renamed := range []struct {
		old, current string
		value        *int
		target       *int
	}{
		{"inboxes_per_account", "sessions_per_account", c.Quotas.InboxesPerAccount, &c.Quotas.SessionsPerAccount},
		{"active_subscriptions_per_inbox", "active_subscriptions_per_session", c.Quotas.ActiveSubscriptionsPerInbox, &c.Quotas.ActiveSubscriptionsPerSession},
	} {
		if renamed.value == nil {
			continue
		}
		if _, both := set[renamed.current]; both {
			return fmt.Errorf("quotas.%s replaces quotas.%s; set only one", renamed.current, renamed.old)
		}
		*renamed.target = *renamed.value
	}
	return nil
}

// githubEnabled is whether any GitHub provider setting differs from its default. The settings without a default are the
// App's ID and secrets, so a block that sets nothing else is not one.
func (c *config) githubEnabled() bool { return c.GitHub.Settings != settings.DefaultSettings() }

func (c *config) validate() error {
	for _, required := range []struct{ name, value string }{
		{"database_url", c.DatabaseURL},
		{"namespace", c.Namespace},
		{"host", c.Host},
		{"actions.url", c.Actions.URL},
		{"session_dispatcher.target", c.SessionDispatcher.Target},
	} {
		if required.value == "" {
			return fmt.Errorf("%s is required", required.name)
		}
	}
	if _, err := c.Actions.grpcEndpoint(); err != nil {
		return err
	}
	callers := []struct {
		name               string
		tls                *peertls.ClientTLS
		tokenFile          string
		expectedServerURIs []string
	}{
		{name: "actions", tls: c.Actions.TLS, tokenFile: c.Actions.TokenFile, expectedServerURIs: []string{peertls.ActionsURI}},
		{name: "session_dispatcher", tls: c.SessionDispatcher.TLS, tokenFile: c.SessionDispatcher.TokenFile, expectedServerURIs: []string{peertls.SessionDispatcherURI}},
	}
	for _, caller := range callers {
		if err := caller.tls.ValidateCaller(caller.tokenFile, peertls.NotificationsURI); err != nil {
			return fmt.Errorf("%s caller authentication: %w", caller.name, err)
		}
		if caller.tls != nil && !slices.Contains(caller.expectedServerURIs, caller.tls.ServerURI) {
			return fmt.Errorf("%s tls.server_uri must be one of %q", caller.name, caller.expectedServerURIs)
		}
	}
	if err := c.PolicyService.Validate(peertls.NotificationsURI); err != nil {
		return err
	}
	if c.HTTPPort < 1 || c.HTTPPort > 65535 {
		return errors.New("http_port must be between 1 and 65535")
	}
	if err := c.RPC.Validate(); err != nil {
		return fmt.Errorf("rpc listener: %w", err)
	}
	if err := auth.ValidateServiceCallers(c.OperatorReaderServices); err != nil {
		return fmt.Errorf("invalid operator_reader_services: %w", err)
	}
	for _, quota := range []struct {
		name  string
		value int
	}{
		{"quotas.sessions_per_account", c.Quotas.SessionsPerAccount},
		{"quotas.active_subscriptions_per_session", c.Quotas.ActiveSubscriptionsPerSession},
	} {
		if quota.value < 1 {
			return fmt.Errorf("%s must be at least 1", quota.name)
		}
	}
	timeouts := []struct {
		name  string
		value float64
	}{
		{"actions.request_timeout_s", c.Actions.RequestTimeoutSeconds},
		{"session_dispatcher.request_timeout_s", c.SessionDispatcher.RequestTimeoutSeconds},
		{"request_timeout_s", c.RequestTimeoutSeconds},
	}
	for _, timeout := range timeouts {
		if !(timeout.value > 0) || math.IsInf(timeout.value, 0) {
			return fmt.Errorf("%s must be a finite number above 0", timeout.name)
		}
	}
	if err := c.GitHub.Retention.Validate(); err != nil {
		return err
	}
	if c.githubEnabled() {
		return c.GitHub.Validate()
	}
	return nil
}

// seconds saturates a huge setting instead of overflowing time.Duration.
func seconds(value float64) time.Duration {
	return time.Duration(min(value, math.MaxInt32) * float64(time.Second))
}
