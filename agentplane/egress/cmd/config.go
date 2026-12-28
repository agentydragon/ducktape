package main

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/egressconfig"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/proxy"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/proto"
)

const (
	configFileEnv  = "AGENTPLANE_EGRESS_CONFIG_FILE"
	databaseURLEnv = "AGENTPLANE_EGRESS_DATABASE_URL"
)

// config is the settings file (config.proto) with its defaults applied, plus what the file doesn't hold: the
// history database URL, which a Secret supplies through the environment, the parsed exempt networks and the resolved
// durations.
type config struct {
	settings       *egressconfig.Settings
	databaseURL    string
	exemptNetworks []netip.Prefix
	durations      durations
	upstreamPools  proxy.UpstreamPoolLimits
	githubAPI      githubAPI
}

// durations are the settings' Duration fields, resolved once. Zero PostgreSQL durations mean no
// postgres block.
type durations struct {
	databaseOperationTimeout                                        time.Duration
	idleTimeout, readHeaderTimeout, decisionRetention               time.Duration
	postgresCancelTimeout, postgresSetupTimeout, postgresDrainGrace time.Duration
}

// githubAPI is the GitHub API gate. Zero authorTimeout means unset.
type githubAPI struct {
	enabled                  bool
	authorTimeout            time.Duration
	stackPRLookupParallelism int
}

// resolveGitHubAPI reads github_api; absent leaves the gate off.
func resolveGitHubAPI(s *egressconfig.Settings) githubAPI {
	api := s.GetGithubApi()
	if api == nil {
		return githubAPI{}
	}
	return githubAPI{
		enabled:                  true,
		authorTimeout:            api.GetAuthorTimeout().AsDuration(),
		stackPRLookupParallelism: int(api.GetStackPrLookupParallelism()),
	}
}

func resolveUpstreamPools(p *egressconfig.UpstreamPools) proxy.UpstreamPoolLimits {
	if p == nil {
		// During rollout the new binary may start with the previous ConfigMap.
		return proxy.UpstreamPoolLimits{
			MaxCachedUpstreams: 256, MaxIdlePerUpstream: 4,
			IdleTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second,
		}
	}
	return proxy.UpstreamPoolLimits{
		MaxCachedUpstreams:  int(p.GetMaxCachedUpstreams()),
		MaxIdlePerUpstream:  int(p.GetMaxIdlePerUpstream()),
		IdleTimeout:         p.GetIdleTimeout().AsDuration(),
		TLSHandshakeTimeout: p.GetTlsHandshakeTimeout().AsDuration(),
	}
}

func resolveDurations(s *egressconfig.Settings) durations {
	postgres := s.GetPostgres()
	return durations{
		databaseOperationTimeout: protosettings.DurationOr(s.GetDatabaseOperationTimeout(), 2*time.Second),
		idleTimeout:              s.GetIdleTimeout().AsDuration(),
		readHeaderTimeout:        s.GetReadHeaderTimeout().AsDuration(),
		decisionRetention:        protosettings.DurationOr(s.GetDecisionRetention(), 7*24*time.Hour),
		postgresCancelTimeout:    postgres.GetCancelTimeout().AsDuration(),
		postgresSetupTimeout:     postgres.GetSetupTimeout().AsDuration(),
		postgresDrainGrace:       postgres.GetDrainGrace().AsDuration(),
	}
}

func applyDefaults(s *egressconfig.Settings) {
	// Previous ConfigMaps predate the configurable cancellation worker ceiling.
	if s.PgcancelWorkerLimit == nil {
		s.PgcancelWorkerLimit = proto.Int32(32)
	}
	if s.AdminListenAddress == nil {
		s.AdminListenAddress = proto.String("0.0.0.0:8081")
	}
	if s.DecisionHistorySize == nil {
		s.DecisionHistorySize = proto.Int32(200)
	}
	if s.DecisionQueueSize == nil {
		s.DecisionQueueSize = proto.Int32(2000)
	}
	if s.DecisionBatchSize == nil {
		s.DecisionBatchSize = proto.Int32(100)
	}
}

func loadConfig() (config, error) {
	path, ok := os.LookupEnv(configFileEnv)
	if !ok || strings.TrimSpace(path) == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	settings := &egressconfig.Settings{}
	if err := protosettings.Load(path, settings); err != nil {
		return config{}, fmt.Errorf("decode egress settings file: %w", err)
	}
	applyDefaults(settings)
	c := config{
		settings: settings, databaseURL: os.Getenv(databaseURLEnv),
		upstreamPools: resolveUpstreamPools(settings.GetUpstreamPools()),
		durations:     resolveDurations(settings), githubAPI: resolveGitHubAPI(settings),
	}
	for _, network := range settings.GetExemptNetworks() {
		// The schema's ip_prefix rule already holds; this only converts.
		prefix, err := netip.ParsePrefix(network)
		if err != nil {
			return config{}, fmt.Errorf("exempt_networks: %w", err)
		}
		c.exemptNetworks = append(c.exemptNetworks, prefix)
	}
	if err := validateConfig(c); err != nil {
		return config{}, err
	}
	return c, nil
}

// validateConfig checks what config.proto cannot express; protosettings.Load has applied the schema's rules.
func validateConfig(c config) error {
	if strings.TrimSpace(c.databaseURL) == "" {
		return errors.New("database_url is required")
	}
	if err := auth.ValidateServiceCallers(c.settings.GetAdminGrpcServiceCallers()); err != nil {
		return fmt.Errorf("invalid admin_grpc_service_callers: %w", err)
	}
	return identitycache.PeerFromConfig(c.settings.GetPolicyService()).Validate(peertls.EgressProxyURI)
}
