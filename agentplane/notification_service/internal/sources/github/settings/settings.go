package settings

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Settings is the effective GitHub configuration. Static fields decode from the `github` YAML block; credentials are
// populated from their explicit Secret-backed environment inputs after decoding.
type Settings struct {
	AsyncReceipts bool   `mapstructure:"async_receipts"`
	WakeMode      string `mapstructure:"wake_mode"`
	// APIURL is the trusted GitHub REST API base URL; it receives App JWTs and installation tokens. A path prefix
	// (GitHub Enterprise's /api/v3) is allowed.
	APIURL                string  `mapstructure:"api_url"`
	RequestTimeoutSeconds float64 `mapstructure:"request_timeout_s"`
	// APIVersion is the X-GitHub-Api-Version date. YAML needs it quoted, or it reads as a timestamp.
	APIVersion string `mapstructure:"api_version"`
	// AppID is the public numeric GitHub App ID, not a secret.
	AppID int64 `mapstructure:"app_id"`
	// PrivateKey is the App's PEM private key.
	PrivateKey string `mapstructure:"-"`
	// WebhookSecret is the HMAC key GitHub signs webhook deliveries with.
	WebhookSecret string `mapstructure:"-"`
	// FreshnessSeconds bounds the age of shared GitHub access validation and subject repair.
	FreshnessSeconds int `mapstructure:"freshness_seconds"`
	// ForkNegativeTTLSeconds controls reuse of an installation lookup 404 during PR repair.
	ForkNegativeTTLSeconds int `mapstructure:"fork_negative_ttl_seconds"`
	// An omitted interval inherits FreshnessSeconds for deployed settings files from before PR repair.
	PRRepairIntervalSeconds *int `mapstructure:"pr_repair_interval_seconds"`
	PRAPIRequestsPerHour    int  `mapstructure:"pr_api_requests_per_hour"`
	PRAPIRequestBurst       int  `mapstructure:"pr_api_request_burst"`
	// MaxBodyBytes bounds a raw webhook request body.
	MaxBodyBytes int `mapstructure:"max_body_bytes"`
	// WebhookConcurrency bounds buffered requests through durable commit. Queued requests wait before body reads.
	WebhookConcurrency int `mapstructure:"webhook_concurrency"`
	WebhookQueueSize   int `mapstructure:"webhook_queue_size"`
	WebhookQueueWaitMS int `mapstructure:"webhook_queue_wait_ms"`
	WebhookTimeoutMS   int `mapstructure:"webhook_timeout_ms"`
}

// DefaultSettings is Settings with every default applied: the settings with no default are AppID, PrivateKey and
// WebhookSecret, which Validate requires.
func DefaultSettings() Settings {
	return Settings{
		WakeMode:              "app",
		APIURL:                "https://api.github.com",
		RequestTimeoutSeconds: 5,
		APIVersion:            "2022-11-28",
		FreshnessSeconds:      600,
		PRAPIRequestsPerHour:  3600,
		PRAPIRequestBurst:     32,
		MaxBodyBytes:          1024 * 1024,
		WebhookConcurrency:    8,
		WebhookQueueWaitMS:    250,
		WebhookTimeoutMS:      10000,
	}
}

// Validate reports the first setting out of range. Its errors name the setting, never its value.
func (s Settings) Validate() error {
	switch s.WakeMode {
	case "app", "shadow", "targeted":
	default:
		return errors.New("github.wake_mode must be app, shadow or targeted")
	}
	if err := validateAPIURL(s.APIURL); err != nil {
		return err
	}
	if !(s.RequestTimeoutSeconds > 0) || math.IsInf(s.RequestTimeoutSeconds, 0) {
		return errors.New("github.request_timeout_s must be a finite number above 0")
	}
	if version, err := time.Parse(time.DateOnly, s.APIVersion); err != nil || version.Format(time.DateOnly) != s.APIVersion {
		return errors.New("github.api_version must be a YYYY-MM-DD date")
	}
	if s.AppID <= 0 {
		return errors.New("github.app_id must be above 0")
	}
	if s.PrivateKey == "" {
		return errors.New("github.private_key is required")
	}
	if utf8.RuneCountInString(s.WebhookSecret) < 16 {
		return errors.New("github.webhook_secret must be at least 16 characters")
	}
	for _, bound := range []struct {
		name            string
		value, low, max int
	}{
		{"fork_negative_ttl_seconds", s.ForkNegativeTTLSeconds, 0, 3600},
		{"freshness_seconds", s.FreshnessSeconds, 60, 3600},
		{"pr_repair_interval_seconds", s.prRepairSeconds(), s.FreshnessSeconds, 86400},
		{"pr_api_requests_per_hour", s.PRAPIRequestsPerHour, 1, 5000},
		{"pr_api_request_burst", s.PRAPIRequestBurst, 1, 100},
		{"max_body_bytes", s.MaxBodyBytes, 1024, 25 * 1024 * 1024},
		{"webhook_concurrency", s.WebhookConcurrency, 1, 64},
		{"webhook_queue_size", s.WebhookQueueSize, 0, 1024},
		{"webhook_queue_wait_ms", s.WebhookQueueWaitMS, 1, 10000},
		{"webhook_timeout_ms", s.WebhookTimeoutMS, 1, 60000},
	} {
		if bound.value < bound.low || bound.value > bound.max {
			return fmt.Errorf("github.%s must be between %d and %d", bound.name, bound.low, bound.max)
		}
	}
	if s.WebhookQueueWaitMS >= s.WebhookTimeoutMS {
		return errors.New("github.webhook_queue_wait_ms must leave time for ingestion")
	}
	return nil
}

func (s Settings) PRRepairInterval() time.Duration {
	return time.Duration(s.prRepairSeconds()) * time.Second
}

func (s Settings) prRepairSeconds() int {
	if s.PRRepairIntervalSeconds != nil {
		return *s.PRRepairIntervalSeconds
	}
	return s.FreshnessSeconds
}

func validateAPIURL(raw string) error {
	parsed, err := url.Parse(raw)
	// A query or fragment, even an empty one, would be dropped when paths are appended.
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
		parsed.User != nil || strings.ContainsAny(raw, "?#") {
		return errors.New("github.api_url must be an http or https URL without credentials, query or fragment")
	}
	return nil
}

// RequestTimeout saturates a huge setting instead of overflowing time.Duration.
func (s Settings) RequestTimeout() time.Duration {
	return time.Duration(min(s.RequestTimeoutSeconds, math.MaxInt32) * float64(time.Second))
}
