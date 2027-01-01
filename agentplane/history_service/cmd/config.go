package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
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
// supplies.
type config struct {
	settings    *historyconfig.Settings
	databaseURL string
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
	if err := c.validate(); err != nil {
		return config{}, err
	}
	return c, nil
}

// validate checks what config.proto cannot express; protosettings.Load has applied the schema's rules.
func (c config) validate() error {
	s := c.settings
	if _, err := c.historyMethods(nil); err != nil {
		return err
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

// historyMethods binds direct readers while keeping the Identity and delegation rules independent.
func (c config) historyMethods(subjects auth.SubjectResolver) (auth.Methods, error) {
	methods := rpc.Methods(subjects)
	legacy := c.settings.GetReaderServiceCallers()
	grants := c.settings.GetServiceCallerMethods()
	if grants == nil {
		methods, err := methods.WithServiceCallers(rpc.ReadMethods(), legacy)
		if err != nil {
			return nil, fmt.Errorf("reader_service_callers: %w", err)
		}
		return methods, nil
	}
	if len(legacy) != 0 {
		return nil, errors.New("service_caller_methods and reader_service_callers cannot be combined")
	}
	byMethod := make(map[string][]string)
	for _, caller := range slices.Sorted(maps.Keys(grants.GetCallers())) {
		for _, name := range grants.GetCallers()[caller].GetMethods() {
			if _, ok := methods[name]; !ok {
				return nil, fmt.Errorf("service_caller_methods: unknown HistoryService read RPC %q", name)
			}
			byMethod[name] = append(byMethod[name], caller)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(byMethod)) {
		var err error
		methods, err = methods.WithServiceCallers([]string{name}, byMethod[name])
		if err != nil {
			return nil, fmt.Errorf("service_caller_methods: %w", err)
		}
	}
	return methods, nil
}

func (c config) policyService() identitycache.Peer {
	return identitycache.PeerFromConfig(c.settings.GetPolicyService())
}

func (c config) requestTimeout() time.Duration {
	return c.settings.GetRequestTimeout().AsDuration()
}

func (c config) migrationTimeout() time.Duration {
	return c.settings.GetMigrationTimeout().AsDuration()
}

// backgroundMigrations bounds the serving Runner and the Goose steps that require its migrations finished.
func (c config) backgroundMigrations() background.Options {
	return background.OptionsFromConfig(c.settings.GetBackgroundMigrations())
}

func (c config) foldInterval() time.Duration {
	return c.settings.GetFoldInterval().AsDuration()
}

func (c config) watchLease() time.Duration {
	return c.settings.GetWatchLease().AsDuration()
}

// eventBlockCodec names the eventblock codec for compression; absent means zstd.
func eventBlockCodec(file *historyconfig.EventBlockProfile) string {
	switch compression := file.GetCompression(); compression {
	case historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_UNSPECIFIED, historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_ZSTD:
		return "zstd"
	default:
		return compression.String()
	}
}

func blockProfile(settings *historyconfig.Ingress) eventblock.Profile {
	file := settings.GetEventBlockProfile()
	return eventblock.Profile{
		ReadLimits: blockLimits(file.GetReadLimits()), WriteLimits: blockLimits(file.GetWriteLimits()),
		TargetBytes: int(file.GetTargetBytes()), TargetEntries: int(file.GetTargetEntries()),
		Codec: eventBlockCodec(file), Level: int(file.GetLevel()),
	}
}

func eventPackers(settings *historyconfig.Ingress) (map[historypb.EventKind]*eventblock.Packer, error) {
	profile := blockProfile(settings)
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

func blockLimits(file *historyconfig.EventBlockLimits) eventblock.Limits {
	if file == nil {
		return eventblock.Limits{}
	}
	return eventblock.Limits{MaxBytes: int(file.GetMaxBytes()), MaxEntries: int(file.GetMaxEntries())}
}
