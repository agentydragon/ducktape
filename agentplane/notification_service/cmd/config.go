package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/durations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	settingPrefix        = "AGENTPLANE_NOTIFICATIONS_"
	databaseURLSecretEnv = settingPrefix + "DATABASE_URL"
)

// config is the settings file (config.proto) plus the Secrets the file never holds, each read from its own
// environment variable: the database URL and the GitHub App's private key and webhook secret.
type config struct {
	settings *notificationconfig.Settings
	// githubApp is the GitHub App the settings configure; nil disables the source.
	githubApp           *notificationconfig.GitHubApp
	databaseURL         string
	githubPrivateKey    string
	githubWebhookSecret string
}

func loadConfig() (config, error) {
	path := strings.TrimSpace(os.Getenv(settingPrefix + "CONFIG_FILE"))
	if path == "" {
		return config{}, errors.New("Notification Service settings file path is required")
	}
	var settings notificationconfig.Settings
	if err := protosettings.Load(path, &settings); err != nil {
		return config{}, protosettings.Redact("Notification Service", err)
	}
	c := config{
		settings:            &settings,
		githubApp:           githubApp(settings.GetGithub()),
		databaseURL:         os.Getenv(databaseURLSecretEnv),
		githubPrivateKey:    os.Getenv(settingPrefix + "GITHUB__PRIVATE_KEY"),
		githubWebhookSecret: os.Getenv(settingPrefix + "GITHUB__WEBHOOK_SECRET"),
	}
	if err := c.validate(); err != nil {
		return config{}, err
	}
	return c, nil
}

// githubEnabled is whether the settings configure the GitHub App; a github block holding only retention does not.
func (c config) githubEnabled() bool {
	return c.githubApp != nil
}

// githubApp is github.app, else one built from the deprecated flat App fields when github.app_id is set, with their
// defaults made explicit; nil when neither configures the App.
// CLEANUP(added 2026-12-17): return github.app alone once the flat App fields are reserved.
func githubApp(github *notificationconfig.GitHub) *notificationconfig.GitHubApp {
	if app := github.GetApp(); app != nil {
		return app
	}
	if github == nil || github.AppId == nil {
		return nil
	}
	return &notificationconfig.GitHubApp{
		AppId:                github.AppId,
		AsyncReceipts:        proto.Bool(github.GetAsyncReceipts()),
		WakePolicy:           legacyWakePolicy(github).Enum(),
		ApiUrl:               proto.String(github.GetApiUrl()),
		RequestTimeout:       durationpb.New(durations.GitHubRequestTimeout(github)),
		ApiVersion:           proto.String(github.GetApiVersion()),
		Freshness:            durationpb.New(durations.Freshness(github)),
		PrRepairInterval:     durationpb.New(durations.PRRepairInterval(github)),
		PrApiRequestsPerHour: proto.Int32(github.GetPrApiRequestsPerHour()),
		PrApiRequestBurst:    proto.Int32(github.GetPrApiRequestBurst()),
		MaxBodyBytes:         proto.Int32(github.GetMaxBodyBytes()),
		WebhookConcurrency:   proto.Int32(github.GetWebhookConcurrency()),
		WebhookQueueSize:     proto.Int32(github.GetWebhookQueueSize()),
		WebhookQueueWait:     durationpb.New(durations.WebhookQueueWait(github)),
		WebhookTimeout:       durationpb.New(durations.WebhookTimeout(github)),
	}
}

var legacyWakePolicies = map[string]notificationconfig.WakeMode{
	"app":      notificationconfig.WakeMode_WAKE_MODE_APP,
	"shadow":   notificationconfig.WakeMode_WAKE_MODE_SHADOW,
	"targeted": notificationconfig.WakeMode_WAKE_MODE_TARGETED,
}

// legacyWakePolicy is the flat wake_policy, else the deprecated wake_mode string.
func legacyWakePolicy(github *notificationconfig.GitHub) notificationconfig.WakeMode {
	if github.WakePolicy != nil {
		return github.GetWakePolicy()
	}
	return legacyWakePolicies[github.GetWakeMode()]
}

func (c config) policyService() identitycache.Peer {
	return identitycache.PeerFromConfig(c.settings.GetPolicyService())
}

func (c config) quotas() subscriptionstore.Quotas {
	q := c.settings.GetQuotas()
	return subscriptionstore.Quotas{
		SessionsPerAccount:            int(q.GetSessionsPerAccount()),
		ActiveSubscriptionsPerSession: int(q.GetActiveSubscriptionsPerSession()),
	}
}

// validate holds the rules config.proto can't state: URL and date shapes, SPIFFE identities and the Secrets. Its
// errors name the setting, never its value.
func (c config) validate() error {
	s := c.settings
	if c.databaseURL == "" {
		return errors.New("database_url is required")
	}
	if _, err := actionsEndpoint(s.GetActions().GetUrl()); err != nil {
		return err
	}
	if err := c.policyService().Validate(peertls.NotificationsURI); err != nil {
		return err
	}
	if err := auth.ValidateServiceCallers(s.GetOperatorReaderServices()); err != nil {
		return fmt.Errorf("invalid operator_reader_services: %w", err)
	}
	if !c.githubEnabled() {
		if c.githubPrivateKey != "" || c.githubWebhookSecret != "" {
			return errors.New("the GitHub App's Secrets require github.app_id")
		}
		return nil
	}
	app := c.githubApp
	apiURL := app.GetApiUrl()
	parsed, err := url.Parse(apiURL)
	// A query or fragment, even an empty one, would be dropped when paths are appended.
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || strings.ContainsAny(apiURL, "?#") {
		return errors.New("github.api_url must be an http or https URL without credentials, query or fragment")
	}
	if version, err := time.Parse(time.DateOnly, app.GetApiVersion()); err != nil || version.Format(time.DateOnly) != app.GetApiVersion() {
		return errors.New("github.api_version must be a YYYY-MM-DD date")
	}
	if c.githubPrivateKey == "" {
		return errors.New("github.private_key is required")
	}
	if utf8.RuneCountInString(c.githubWebhookSecret) < 16 {
		return errors.New("github.webhook_secret must be at least 16 characters")
	}
	return nil
}

// actionsEndpoint is the gRPC target for the Action Service's http(s) origin; the peer's tls block sets the transport.
func actionsEndpoint(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("actions.url must be an http or https origin without credentials, path, query or fragment")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.Opaque != "" || (parsed.Path != "" && parsed.Path != "/") || parsed.RawPath != "" ||
		parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" ||
		strings.ContainsAny(raw, "?#") || strings.HasSuffix(parsed.Host, ":") {
		return "", errors.New("actions.url must be an http or https origin without credentials, path, query or fragment")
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
			return "", errors.New("actions.url has an invalid port")
		}
		port = strconv.Itoa(number)
	}
	return net.JoinHostPort(parsed.Hostname(), port), nil
}

// wakeMode is the publication mode of app; an absent App or wake_policy means "app".
func wakeMode(app *notificationconfig.GitHubApp) string {
	switch app.GetWakePolicy() {
	case notificationconfig.WakeMode_WAKE_MODE_SHADOW:
		return "shadow"
	case notificationconfig.WakeMode_WAKE_MODE_TARGETED:
		return "targeted"
	default:
		return "app"
	}
}
