package main

import (
	"errors"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

const (
	settingPrefix = "AGENTPLANE_GITHUB_OBSERVER_"
)

// config is the settings file (config.proto) plus the Secrets the file never holds, each read from its own
// environment variable: the database URL and the GitHub App's private key and webhook secret.
type config struct {
	settings *observerconfig.Settings
	// githubApp is the GitHub App the settings configure; nil disables the source.
	githubApp           *observerconfig.GitHubApp
	databaseURL         string
	githubPrivateKey    string
	githubWebhookSecret string
}

func loadConfig() (config, error) {
	prefix := settingPrefix
	if _, present := os.LookupEnv(prefix + "CONFIG_FILE"); !present {
		prefix = "AGENTPLANE_NOTIFICATIONS_"
	}
	path := strings.TrimSpace(os.Getenv(prefix + "CONFIG_FILE"))
	if path == "" {
		return config{}, errors.New("GitHub Observer settings file path is required")
	}
	var settings observerconfig.Settings
	if err := protosettings.Load(path, &settings); err != nil {
		return config{}, protosettings.Redact("GitHub Observer", err)
	}
	c := config{
		settings:            &settings,
		githubApp:           settings.GetGithub().GetApp(),
		databaseURL:         os.Getenv(prefix + "DATABASE_URL"),
		githubPrivateKey:    os.Getenv(prefix + "GITHUB__PRIVATE_KEY"),
		githubWebhookSecret: os.Getenv(prefix + "GITHUB__WEBHOOK_SECRET"),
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

// validate holds the rules config.proto can't state: URL and date shapes, SPIFFE identities and the Secrets. Its
// errors name the setting, never its value.
func (c config) validate() error {
	if c.databaseURL == "" {
		return errors.New("database_url is required")
	}
	if !c.githubEnabled() {
		if c.githubPrivateKey != "" || c.githubWebhookSecret != "" {
			return errors.New("the GitHub App's Secrets require github.app")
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

// wakeMode is the publication mode of app; an absent App or wake_policy means "app".
func wakeMode(app *observerconfig.GitHubApp) string {
	switch app.GetWakePolicy() {
	case observerconfig.WakeMode_WAKE_MODE_SHADOW:
		return "shadow"
	case observerconfig.WakeMode_WAKE_MODE_TARGETED:
		return "targeted"
	default:
		return "app"
	}
}

func databaseEnv() string {
	const current = settingPrefix + "DATABASE_URL"
	if _, present := os.LookupEnv(current); present {
		return current
	}
	return "AGENTPLANE_NOTIFICATIONS_DATABASE_URL"
}
