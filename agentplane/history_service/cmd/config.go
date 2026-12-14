package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
)

const (
	settingPrefix                  = "AGENTPLANE_HISTORY_SERVICE_"
	databaseURLKey                 = settingPrefix + "DATABASE_URL"
	defaultMigrationTimeoutSeconds = 600
	maxHTTPBodyGCIntervalSeconds   = 86400
	maxDurationSeconds             = float64((1<<63 - 1) / int64(time.Second))
)

// config is the History Service's deployment contract: static settings come from the YAML file named by
// AGENTPLANE_HISTORY_SERVICE_CONFIG_FILE. The database URL is the only service-specific runtime environment input.
//
// The database URL is a Secret, so it is an environment value.
type config struct {
	PolicyNamespace         string  `mapstructure:"policy_namespace"`
	DatabaseURL             string  `mapstructure:"-"`
	MigrationTimeoutSeconds float64 `mapstructure:"migration_timeout_s"`
	// ReaderServiceCallers are exact component SPIFFE IDs admitted as backend-wide History readers.
	ReaderServiceCallers []string                      `mapstructure:"reader_service_callers"`
	ServiceDelegation    *auth.ServiceDelegationConfig `mapstructure:"service_delegation"`
	// RequestTimeoutSeconds bounds a call's backend work and each write to a watch stream.
	RequestTimeoutSeconds float64            `mapstructure:"request_timeout_s"`
	RPC                   listener.Config    `mapstructure:"rpc"`
	PolicyService         identitycache.Peer `mapstructure:"policy_service"`
	Ingress               ingressConfig      `mapstructure:"ingress"`
	FoldConcurrency       int                `mapstructure:"fold_concurrency"`
	// FoldPageSize is how many entries a cycle folds per Session; the history store serves at most 1000.
	FoldPageSize             int     `mapstructure:"fold_page_size"`
	FoldIntervalSeconds      float64 `mapstructure:"fold_interval_s"`
	NativeFrameReadBatchSize int     `mapstructure:"native_frame_read_batch_size"`
	// WatchLeaseSeconds is how long a watch or follow stream lasts before planned renewal.
	WatchLeaseSeconds float64 `mapstructure:"watch_lease_s"`
}

// ingressConfig is the Session journal ingress's authorization and storage policy. Its RPC shares the service listener.
type ingressConfig struct {
	CommitEntryLimit            int                `mapstructure:"commit_entry_limit"`
	CommitByteLimit             int                `mapstructure:"commit_byte_limit"`
	FrameQueueLimit             int                `mapstructure:"frame_queue_limit"`
	EventBlockWrites            bool               `mapstructure:"event_block_writes"`
	EventBlockProfile           eventblock.Profile `mapstructure:"event_block_profile"`
	EventBlockTargetBytesByKind map[string]int     `mapstructure:"event_block_target_bytes_by_kind"`

	// WriterNamespaces scopes the live workload Identity credential records resolved for journal writers.
	WriterNamespaces []string `mapstructure:"writer_namespaces"`
	// SamplerServiceActor is the exact service SVID admitted to push central sampler journals.
	SamplerServiceActor string `mapstructure:"sampler_service_actor"`
	// AllowSamplerProtection gates new proofs. Existing protection always applies.
	AllowSamplerProtection bool `mapstructure:"allow_sampler_protection"`
	// SettleDeltas removes an item's streamed delta entries from stored history once its retained completion
	// provably holds their concatenation. Off keeps every entry, for debugging.
	SettleDeltas bool `mapstructure:"settle_deltas"`
	// Omission keeps legacy non-digest records inline; digest-bearing records use the default
	// indefinite retention policy. An explicit value controls separately retained body copies.
	HTTPBodyRetention *string `mapstructure:"http_body_retention"`
	// HTTPBodyGCBatchSize and HTTPBodyGCIntervalSeconds tune expired-body deletion independently.
	// Omission preserves the existing fold page size and interval.
	HTTPBodyGCBatchSize       *int     `mapstructure:"http_body_gc_batch_size"`
	HTTPBodyGCIntervalSeconds *float64 `mapstructure:"http_body_gc_interval_s"`
}

func (c ingressConfig) httpBodyGCBatchSize(fallback int) int {
	if c.HTTPBodyGCBatchSize != nil {
		return *c.HTTPBodyGCBatchSize
	}
	return fallback
}

func (c ingressConfig) httpBodyGCInterval(fallback float64) time.Duration {
	seconds := fallback
	if c.HTTPBodyGCIntervalSeconds != nil {
		seconds = *c.HTTPBodyGCIntervalSeconds
	}
	return time.Duration(seconds * float64(time.Second))
}

func (c ingressConfig) packers() (map[historypb.EventKind]*eventblock.Packer, error) {
	profile := c.EventBlockProfile
	if profile.Codec != "zstd" {
		return nil, fmt.Errorf("invalid event block codec %q", profile.Codec)
	}
	byKind := map[historypb.EventKind]int{}
	for name, size := range c.EventBlockTargetBytesByKind {
		n, ok := historypb.EventKind_value["EVENT_KIND_"+strings.ToUpper(name)]
		if !ok || n == 0 {
			return nil, fmt.Errorf("invalid event block kind %q", name)
		}
		byKind[historypb.EventKind(n)] = size
	}
	build := func(size int) (*eventblock.Packer, error) {
		perKind := profile
		perKind.TargetBytes = size
		return eventblock.NewPacker(perKind)
	}
	base, err := build(profile.TargetBytes)
	if err != nil {
		return nil, err
	}
	result := map[historypb.EventKind]*eventblock.Packer{}
	for n := range historypb.EventKind_name {
		if n != 0 {
			result[historypb.EventKind(n)] = base
		}
	}
	for k, v := range byKind {
		p, err := build(v)
		if err != nil {
			return nil, err
		}
		result[k] = p
	}
	return result, nil
}

func defaultConfig() config {
	return config{
		RequestTimeoutSeconds: 15, MigrationTimeoutSeconds: defaultMigrationTimeoutSeconds,
		RPC:             listener.Config{ListenAddress: "0.0.0.0:8080"},
		Ingress:         ingressConfig{SettleDeltas: true, EventBlockProfile: eventblock.DefaultProfile(32), EventBlockTargetBytesByKind: map[string]int{"BOUNDARY_RECORD": 2 << 20}},
		FoldConcurrency: 4, FoldPageSize: 1000, FoldIntervalSeconds: 2,
		NativeFrameReadBatchSize: 200, WatchLeaseSeconds: 300,
	}
}

func requiredDatabaseURL() (string, error) {
	value := os.Getenv(databaseURLKey)
	if value == "" {
		return "", errors.New("database_url is required")
	}
	return value, nil
}

func loadConfig() (config, error) {
	path := strings.TrimSpace(os.Getenv(settingPrefix + "CONFIG_FILE"))
	if path == "" {
		return config{}, fmt.Errorf("%s is required", settingPrefix+"CONFIG_FILE")
	}
	c := defaultConfig()
	if _, err := configfile.DecodeMapstructureFile(path, &c, configfile.MapstructureOptions{IgnoreUnknownFields: true, ForbiddenPaths: []string{"kubeconfig", "resolve_workloads_via_policy_service", "database_url"}}); err != nil {
		return config{}, configfile.RedactMapstructureError("History Service", err)
	}
	databaseURL, err := requiredDatabaseURL()
	if err != nil {
		return config{}, err
	}
	c.DatabaseURL = databaseURL
	if err := c.validate(); err != nil {
		return config{}, err
	}
	return c, nil
}

func (c *config) validate() error {
	if err := auth.ValidateServiceCallers(c.ReaderServiceCallers); err != nil {
		return fmt.Errorf("invalid reader_service_callers: %w", err)
	}
	if d := c.ServiceDelegation; d != nil {
		if err := d.Validate(); err != nil {
			return fmt.Errorf("service_delegation: %w", err)
		}
	}
	if err := c.PolicyService.Validate(peertls.HistoryIngressURI); err != nil {
		return err
	}
	if c.Ingress.AllowSamplerProtection && c.Ingress.SamplerServiceActor == "" {
		return errors.New("ingress.allow_sampler_protection requires ingress.sampler_service_actor")
	}
	if c.Ingress.SamplerServiceActor != "" {
		if err := auth.ValidateServiceCallers([]string{c.Ingress.SamplerServiceActor}); err != nil {
			return fmt.Errorf("invalid ingress.sampler_service_actor: %w", err)
		}
	}
	if c.Ingress.HTTPBodyRetention != nil {
		if _, err := storage.ParseHTTPBodyRetention(*c.Ingress.HTTPBodyRetention); err != nil {
			return fmt.Errorf("invalid ingress.http_body_retention: %w", err)
		}
	}
	if size := c.Ingress.HTTPBodyGCBatchSize; size != nil && (*size < 1 || *size > 1000) {
		return errors.New("ingress.http_body_gc_batch_size must be between 1 and 1000")
	}
	if interval := c.Ingress.HTTPBodyGCIntervalSeconds; interval != nil &&
		(math.IsNaN(*interval) || math.IsInf(*interval, 0) || *interval < 0.001 || *interval > maxHTTPBodyGCIntervalSeconds) {
		return errors.New("ingress.http_body_gc_interval_s must be at least 0.001 and at most 86400 seconds")
	}
	if err := c.RPC.Validate(); err != nil {
		return fmt.Errorf("rpc listener: %w", err)
	}
	if c.Ingress.CommitEntryLimit < 1 || c.Ingress.CommitEntryLimit > 4096 {
		return errors.New("ingress.commit_entry_limit must be between 1 and 4096")
	}
	if c.Ingress.CommitByteLimit < 1 || c.Ingress.CommitByteLimit > 4<<20 {
		return errors.New("ingress.commit_byte_limit must be between 1 and 4194304")
	}
	if c.Ingress.FrameQueueLimit < 1 || c.Ingress.FrameQueueLimit > 4096 {
		return errors.New("ingress.frame_queue_limit must be between 1 and 4096")
	}
	if len(c.Ingress.WriterNamespaces) == 0 {
		return errors.New("ingress.writer_namespaces must list at least one namespace")
	}
	if c.RequestTimeoutSeconds <= 0 || c.RequestTimeoutSeconds > 60 {
		return errors.New("request_timeout_s must be above 0 and at most 60")
	}
	if !validMigrationTimeout(c.MigrationTimeoutSeconds) {
		return errors.New("migration_timeout_s must be between 0.001 and 86400 seconds")
	}
	if c.FoldConcurrency < 1 || c.FoldConcurrency > 64 {
		return errors.New("fold_concurrency must be between 1 and 64")
	}
	if c.FoldPageSize < 1 || c.FoldPageSize > 1000 {
		return errors.New("fold_page_size must be between 1 and 1000")
	}
	if c.NativeFrameReadBatchSize < 1 {
		return errors.New("native_frame_read_batch_size must be positive")
	}
	if !validDurationSeconds(c.FoldIntervalSeconds) || c.WatchLeaseSeconds <= 0 {
		return errors.New("fold_interval_s must be positive and fit in time.Duration; watch_lease_s must be positive")
	}
	return nil
}

func seconds(value float64) time.Duration { return time.Duration(value * float64(time.Second)) }

func validMigrationTimeout(value float64) bool {
	return !math.IsNaN(value) && value >= 0.001 && value <= 86400
}

func validDurationSeconds(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 1e-9 && value <= maxDurationSeconds
}
