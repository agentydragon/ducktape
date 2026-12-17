package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	retentionpb "github.com/agentydragon/ducktape/agentplane/proto/retention"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

const (
	settingPrefix  = "AGENTPLANE_HISTORY_SERVICE_"
	configFileEnv  = settingPrefix + "CONFIG_FILE"
	databaseURLKey = settingPrefix + "DATABASE_URL"
	// boundaryRecordTargetBytes packs BOUNDARY_RECORD events unless event_block_target_bytes_by_kind names the kind.
	boundaryRecordTargetBytes = 2 << 20
)

// config is the settings file (config.proto) plus what the file does not hold: the database URL, which a Secret
// supplies, and the resolved HTTP body retention.
type config struct {
	settings    *historyconfig.Settings
	databaseURL string
	// httpBodyRetention is nil when the file omits both ingress.retain_http_bodies and ingress.http_body_retention.
	httpBodyRetention *storage.HTTPBodyRetentionPolicy
}

func requiredDatabaseURL() (string, error) {
	value := os.Getenv(databaseURLKey)
	if value == "" {
		return "", errors.New("database_url is required")
	}
	return value, nil
}

func loadConfig() (config, error) {
	path := strings.TrimSpace(os.Getenv(configFileEnv))
	if path == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	settings := &historyconfig.Settings{}
	if err := protosettings.Load(path, settings); err != nil {
		return config{}, protosettings.Redact("History Service", err)
	}
	databaseURL, err := requiredDatabaseURL()
	if err != nil {
		return config{}, err
	}
	c := config{settings: settings, databaseURL: databaseURL}
	if retention := settings.GetIngress().GetRetainHttpBodies(); retention != nil {
		policy := httpBodyRetention(retention)
		c.httpBodyRetention = &policy
	} else if retention := settings.GetIngress().HttpBodyRetention; retention != nil {
		// CLEANUP(added 2026-12-17): drop this legacy branch once http_body_retention is reserved.
		// config.proto checks the shape; the parse also refuses a duration time.Duration cannot hold.
		policy, err := storage.ParseHTTPBodyRetention(*retention)
		if err != nil {
			return config{}, fmt.Errorf("invalid ingress.http_body_retention: %w", err)
		}
		c.httpBodyRetention = &policy
	}
	if err := c.validate(); err != nil {
		return config{}, err
	}
	return c, nil
}

// httpBodyRetention is the policy retain_http_bodies selects. A zero duration keeps no body, like the legacy `none`.
func httpBodyRetention(retention *retentionpb.Retention) storage.HTTPBodyRetentionPolicy {
	if retention.GetIndefinite() != nil {
		return storage.HTTPBodyRetentionPolicy{Retain: true}
	}
	if duration := retention.GetDuration().AsDuration(); duration > 0 {
		return storage.HTTPBodyRetentionPolicy{Retain: true, ExpiresAfter: duration}
	}
	return storage.HTTPBodyRetentionPolicy{}
}

// validate checks what config.proto cannot express; protosettings.Load has applied the schema's rules.
func (c config) validate() error {
	s := c.settings
	if err := auth.ValidateServiceCallers(s.GetReaderServiceCallers()); err != nil {
		return fmt.Errorf("invalid reader_service_callers: %w", err)
	}
	if d := s.GetServiceDelegation(); d != nil {
		if err := auth.ServiceDelegationFromConfig(d).Validate(); err != nil {
			return fmt.Errorf("service_delegation: %w", err)
		}
	}
	if err := c.policyService().Validate(peertls.HistoryIngressURI); err != nil {
		return err
	}
	if actor := s.GetIngress().SamplerServiceActor; actor != nil {
		if err := auth.ValidateServiceCallers([]string{*actor}); err != nil {
			return fmt.Errorf("invalid ingress.sampler_service_actor: %w", err)
		}
	}
	return nil
}

func (c config) policyService() identitycache.Peer {
	return identitycache.PeerFromConfig(c.settings.GetPolicyService())
}

// httpBodyGCBatchSize defaults to the fold page size.
func (c config) httpBodyGCBatchSize() int {
	if size := c.settings.GetIngress().HttpBodyGcBatchSize; size != nil {
		return int(*size)
	}
	return int(c.settings.GetFoldPageSize())
}

func (c config) requestTimeout() time.Duration {
	return protosettings.Duration(c.settings.GetRequestTimeout(), c.settings.GetRequestTimeoutS(), time.Second)
}

func (c config) migrationTimeout() time.Duration {
	return protosettings.Duration(c.settings.GetMigrationTimeout(), c.settings.GetMigrationTimeoutS(), time.Second)
}

func (c config) foldInterval() time.Duration {
	return protosettings.Duration(c.settings.GetFoldInterval(), c.settings.GetFoldIntervalS(), time.Second)
}

func (c config) watchLease() time.Duration {
	return protosettings.Duration(c.settings.GetWatchLease(), c.settings.GetWatchLeaseS(), time.Second)
}

// httpBodyGCInterval defaults to the fold interval.
func (c config) httpBodyGCInterval() time.Duration {
	ingress := c.settings.GetIngress()
	if interval, ok := protosettings.OptionalDuration(ingress.GetHttpBodyGcInterval(), ingress.HttpBodyGcIntervalS, time.Second); ok {
		return interval
	}
	return c.foldInterval()
}

// eventBlockCodec reads compression, else the deprecated codec string.
// CLEANUP(added 2026-12-17): read compression alone once codec is reserved.
func eventBlockCodec(file *historyconfig.EventBlockProfile) string {
	if file.GetCompression() == historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_ZSTD {
		return "zstd"
	}
	return file.GetCodec()
}

func eventPackers(settings *historyconfig.Ingress) (map[historypb.EventKind]*eventblock.Packer, error) {
	file := settings.GetEventBlockProfile()
	profile := eventblock.Profile{
		TargetBytes: int(file.GetTargetBytes()), TargetEntries: int(file.GetTargetEntries()),
		Codec: eventBlockCodec(file), Level: int(file.GetLevel()),
	}
	byKind := map[historypb.EventKind]int{historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD: boundaryRecordTargetBytes}
	for name, size := range settings.GetEventBlockTargetBytesByKind() {
		n, ok := historypb.EventKind_value["EVENT_KIND_"+strings.ToUpper(name)]
		if !ok || n == 0 {
			return nil, fmt.Errorf("invalid event block kind %q", name)
		}
		byKind[historypb.EventKind(n)] = int(size)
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
