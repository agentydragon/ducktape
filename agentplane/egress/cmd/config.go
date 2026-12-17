package main

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/egressconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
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
	githubAPI      githubAPI
}

// durations are the settings' Duration-or-legacy-number fields, resolved once. Zero PostgreSQL durations mean no
// postgres block.
type durations struct {
	idleTimeout, readHeaderTimeout, decisionRetention               time.Duration
	postgresCancelTimeout, postgresSetupTimeout, postgresDrainGrace time.Duration
}

// githubAPI is the GitHub API gate. Zero authorTimeout means unset.
type githubAPI struct {
	enabled                  bool
	authorTimeout            time.Duration
	stackPRLookupParallelism int
}

// resolveGitHubAPI reads github_api or, until producers write it, the legacy feature_gates.github_api,
// github_author_timeout(_seconds) and github_stack_pr_lookup_parallelism. The schema refuses mixing the two forms.
func resolveGitHubAPI(s *egressconfig.Settings) githubAPI {
	if api := s.GetGithubApi(); api != nil {
		return githubAPI{
			enabled:                  true,
			authorTimeout:            api.GetAuthorTimeout().AsDuration(),
			stackPRLookupParallelism: int(api.GetStackPrLookupParallelism()),
		}
	}
	return githubAPI{
		enabled:                  s.GetFeatureGates().GetGithubApi(),
		authorTimeout:            protosettings.Duration(s.GetGithubAuthorTimeout(), s.GetGithubAuthorTimeoutSeconds(), time.Second),
		stackPRLookupParallelism: int(s.GetGithubStackPrLookupParallelism()),
	}
}

func resolveDurations(s *egressconfig.Settings) durations {
	postgres := s.GetPostgres()
	return durations{
		idleTimeout:       protosettings.Duration(s.GetIdleTimeout(), s.GetIdleTimeoutSeconds(), time.Second),
		readHeaderTimeout: protosettings.Duration(s.GetReadHeaderTimeout(), s.GetReadHeaderTimeoutSeconds(), time.Second),
		decisionRetention: cmp.Or(
			protosettings.Duration(s.GetDecisionRetention(), s.GetDecisionRetentionDays(), 24*time.Hour), 7*24*time.Hour,
		),
		postgresCancelTimeout: protosettings.Duration(postgres.GetCancelTimeout(), postgres.GetCancelTimeoutSeconds(), time.Second),
		postgresSetupTimeout:  protosettings.Duration(postgres.GetSetupTimeout(), postgres.GetSetupTimeoutSeconds(), time.Second),
		postgresDrainGrace:    protosettings.Duration(postgres.GetDrainGrace(), postgres.GetDrainGraceSeconds(), time.Second),
	}
}

func applyDefaults(s *egressconfig.Settings) {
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
		durations: resolveDurations(settings), githubAPI: resolveGitHubAPI(settings),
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
