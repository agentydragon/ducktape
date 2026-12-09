package app

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
)

const (
	settingPrefix            = "AGENTPLANE_SESSIONS_"
	dispatcherDatabaseURLEnv = settingPrefix + "DISPATCHER_DATABASE_URL"
)

// config is the Gateway's deployment contract: static settings come from the YAML file named by
// AGENTPLANE_SESSIONS_CONFIG_FILE.
// The database URL is an explicit runtime input.
// Service caller grants contain exact SPIFFE IDs.
type config struct {
	Namespace string `mapstructure:"sandbox_namespace"`
	// PolicyNamespace is the namespace of the PolicyService records this Dispatcher enforces.
	PolicyNamespace string `mapstructure:"policy_namespace"`
	// PolicyService serves Identity reads and workload authentication.
	PolicyService               *identitycache.Peer `mapstructure:"policy_service"`
	DispatcherDatabaseURL       string              `mapstructure:"-"`
	RunnerTokenFile             string              `mapstructure:"runner_token_file"`
	RPC                         listener.Config     `mapstructure:"rpc"`
	GatewayTLS                  *peertls.ClientTLS  `mapstructure:"gateway_tls"`
	RunnerControlTargetTemplate string              `mapstructure:"runner_control_target_template"`
	// EnvironmentServiceTarget is the EnvironmentService target, or a template naming {namespace}, dialed with
	// gateway_tls. It supplies the Sandbox inventory, the uncached reads behind authorization and cleanup, and
	// automatic wake.
	EnvironmentServiceTarget        string                        `mapstructure:"environment_service_target"`
	DispatcherServiceCallers        []string                      `mapstructure:"dispatcher_service_callers"`
	DispatcherActionsServiceMethods []string                      `mapstructure:"dispatcher_actions_service_methods"`
	DispatcherServiceDelegation     *auth.ServiceDelegationConfig `mapstructure:"dispatcher_service_delegation"`
	QueueCap                        int                           `mapstructure:"max_queued_per_session"`
	WatchLeaseSeconds               int                           `mapstructure:"dispatcher_watch_lease_seconds"`
	MailboxMessageBodyBytes         int                           `mapstructure:"mailbox_message_body_limit_bytes"`
	MailboxMessagesPerSender        int                           `mapstructure:"unacknowledged_mailbox_messages_per_sender"`
	MailboxNoticeQuietSeconds       float64                       `mapstructure:"mailbox_notice_quiet_seconds"`
	MailboxNoticeMaxWaitSeconds     float64                       `mapstructure:"mailbox_notice_max_wait_seconds"`
	RunnerTimeoutSeconds            int                           `mapstructure:"runner_request_timeout_seconds"`
	// IdentityClaims is "enabled" or "disabled". Required. Enabled, the Dispatcher claims the Identity of every open
	// Session at PolicyService; disabled, it makes no claim call.
	IdentityClaims string `mapstructure:"identity_claims"`
	// IdentityClaimSyncIntervalSeconds and IdentityClaimTimeoutSeconds are required when claims are enabled and
	// rejected when disabled. The timeout bounds each release, compensation and sync run.
	IdentityClaimSyncIntervalSeconds *int `mapstructure:"identity_claim_sync_interval_seconds"`
	IdentityClaimTimeoutSeconds      *int `mapstructure:"identity_claim_timeout_seconds"`

	CentralSampler *dispatcher.CentralTarget `mapstructure:"central_sampler"`
}

func defaultConfig() config {
	return config{
		RunnerControlTargetTemplate: sandboxapi.RuntimeProxyTargetTemplate(),
		// Omitted, the Environments Service in the Sandbox namespace, which also serves the Runtime proxy.
		EnvironmentServiceTarget: sandboxapi.RuntimeProxyTargetTemplate(),
		QueueCap:                 1000, WatchLeaseSeconds: 300, RunnerTimeoutSeconds: 10,
		MailboxMessageBodyBytes: 32 * 1024, MailboxMessagesPerSender: 128,
		MailboxNoticeQuietSeconds: 2, MailboxNoticeMaxWaitSeconds: 10,
	}
}

func loadConfig() (config, error) {
	path := strings.TrimSpace(os.Getenv(settingPrefix + "CONFIG_FILE"))
	if path == "" {
		return config{}, fmt.Errorf("%s is required", settingPrefix+"CONFIG_FILE")
	}
	c := defaultConfig()
	if _, err := configfile.DecodeMapstructureFile(path, &c, configfile.MapstructureOptions{}); err != nil {
		return config{}, configfile.RedactMapstructureError("Runner Gateway", err)
	}
	c.DispatcherDatabaseURL = os.Getenv(dispatcherDatabaseURLEnv)
	if err := c.validate(); err != nil {
		return config{}, err
	}
	return c, nil
}

func (c *config) validate() error {
	if err := auth.ValidateServiceCallers(c.DispatcherServiceCallers); err != nil {
		return fmt.Errorf("dispatcher_service_callers: %w", err)
	}
	for i, method := range c.DispatcherActionsServiceMethods {
		switch method {
		case dispatcherpb.SessionDispatcher_CreateSession_FullMethodName,
			dispatcherpb.SessionDispatcher_SubmitInput_FullMethodName,
			dispatcherpb.SessionDispatcher_GetDispatch_FullMethodName,
			dispatcherpb.SessionDispatcher_WatchDispatches_FullMethodName,
			dispatcherpb.SessionDispatcher_GetSession_FullMethodName,
			dispatcherpb.SessionDispatcher_CancelDispatch_FullMethodName,
			dispatcherpb.SessionDispatcher_InterruptTurn_FullMethodName,
			dispatcherpb.SessionDispatcher_ChangeModel_FullMethodName,
			dispatcherpb.SessionDispatcher_ChangeReasoningEffort_FullMethodName:
		default:
			return fmt.Errorf("dispatcher_actions_service_methods rejects %q", method)
		}
		if slices.Contains(c.DispatcherActionsServiceMethods[:i], method) {
			return fmt.Errorf("dispatcher_actions_service_methods repeats %q", method)
		}
	}
	if d := c.DispatcherServiceDelegation; d != nil {
		if err := d.Validate(); err != nil {
			return fmt.Errorf("dispatcher_service_delegation: %w", err)
		}
		dispatcherMethods := dispatcher.Methods(auth.Rule{})
		for _, method := range d.Methods {
			if _, ok := dispatcherMethods[method]; !ok {
				return fmt.Errorf("dispatcher_service_delegation method %q must belong to SessionDispatcher", method)
			}
		}
		for _, actor := range d.Actors {
			if actor.ConnectionProvenance {
				return errors.New("Dispatcher service delegation requires Action provenance")
			}
		}
	}

	for _, required := range []struct{ name, value string }{
		{"sandbox_namespace", c.Namespace},
		{"policy_namespace", c.PolicyNamespace},
		{"dispatcher_database_url", c.DispatcherDatabaseURL},
		{"runner_control_target_template", c.RunnerControlTargetTemplate},
		{"environment_service_target", c.EnvironmentServiceTarget},
	} {
		if required.value == "" {
			return fmt.Errorf("%s is required", required.name)
		}
	}
	if strings.Contains(c.EnvironmentServiceTarget, "{sandbox}") {
		return errors.New("environment_service_target names one service for every Sandbox and cannot name {sandbox}")
	}
	databaseURL, err := url.Parse(c.DispatcherDatabaseURL)
	if err != nil || (databaseURL.Scheme != "postgres" && databaseURL.Scheme != "postgresql") {
		return errors.New("dispatcher_database_url must be a PostgreSQL URL")
	}
	if err := c.RPC.Validate(); err != nil {
		return fmt.Errorf("rpc: %w", err)
	}
	if c.GatewayTLS == nil {
		return errors.New("gateway_tls is required for the Gateway's control-Service calls")
	}
	if err := c.GatewayTLS.Validate(); err != nil {
		return fmt.Errorf("gateway_tls: %w", err)
	}
	if c.GatewayTLS.ServerURI != peertls.SessionDispatcherURI && c.GatewayTLS.ServerURI != peertls.SandboxControllerURI {
		return errors.New("gateway_tls.server_uri must identify the Gateway or Environments Runtime proxy")
	}
	if err := c.GatewayTLS.ValidateCaller(c.RunnerTokenFile, peertls.SessionsURI); err != nil {
		return fmt.Errorf("gateway_tls caller authentication: %w", err)
	}
	if err := c.validateIdentityClaims(); err != nil {
		return err
	}
	if c.PolicyService == nil {
		return errors.New("policy_service is required")
	}
	if err := c.PolicyService.Validate(peertls.SessionsURI); err != nil {
		return err
	}
	for _, positive := range []struct {
		name  string
		value int
	}{
		{"max_queued_per_session", c.QueueCap},
		{"dispatcher_watch_lease_seconds", c.WatchLeaseSeconds},
		{"mailbox_message_body_limit_bytes", c.MailboxMessageBodyBytes},
		{"unacknowledged_mailbox_messages_per_sender", c.MailboxMessagesPerSender},
		{"runner_request_timeout_seconds", c.RunnerTimeoutSeconds},
	} {
		if positive.value < 1 {
			return fmt.Errorf("%s must be positive", positive.name)
		}
	}
	if c.MailboxNoticeQuietSeconds < 0 || c.MailboxNoticeQuietSeconds > 3600 {
		return errors.New("mailbox_notice_quiet_seconds must be 0 to 3600")
	}
	if c.MailboxNoticeMaxWaitSeconds <= 0 || c.MailboxNoticeMaxWaitSeconds > 3600 {
		return errors.New("mailbox_notice_max_wait_seconds must be above 0 and at most 3600")
	}
	if target := c.CentralSampler; target != nil {
		if target.Target == "" {
			return errors.New("central_sampler requires a target")
		}
		if target.TLS != nil && target.TLS.ServerURI != peertls.CentralSamplerURI {
			return errors.New("central_sampler.tls.server_uri must identify the Central Sampler")
		}
		if err := target.TLS.ValidateCaller(target.TokenFile, peertls.SessionsURI); err != nil {
			return fmt.Errorf("central_sampler caller authentication: %w", err)
		}
	}

	return nil
}

const (
	identityClaimsEnabled  = "enabled"
	identityClaimsDisabled = "disabled"
)

func (c *config) validateIdentityClaims() error {
	switch c.IdentityClaims {
	case identityClaimsEnabled:
		for _, setting := range []struct {
			name  string
			value *int
		}{
			{"identity_claim_sync_interval_seconds", c.IdentityClaimSyncIntervalSeconds},
			{"identity_claim_timeout_seconds", c.IdentityClaimTimeoutSeconds},
		} {
			if setting.value == nil || *setting.value < 1 {
				return fmt.Errorf("%s is required and positive when identity_claims is enabled", setting.name)
			}
		}
		if *c.IdentityClaimTimeoutSeconds > *c.IdentityClaimSyncIntervalSeconds {
			return errors.New("identity_claim_timeout_seconds must not exceed identity_claim_sync_interval_seconds")
		}
	case identityClaimsDisabled:
		if c.IdentityClaimSyncIntervalSeconds != nil || c.IdentityClaimTimeoutSeconds != nil {
			return errors.New("identity_claim_sync_interval_seconds and identity_claim_timeout_seconds require identity_claims enabled")
		}
	case "":
		return errors.New("identity_claims is required (enabled or disabled)")
	default:
		return errors.New("identity_claims must be enabled or disabled")
	}
	return nil
}

func (c *config) environmentServiceTarget() string {
	return strings.ReplaceAll(c.EnvironmentServiceTarget, "{namespace}", c.Namespace)
}
