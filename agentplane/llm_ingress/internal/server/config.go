package server

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	configFileEnv = "AGENTPLANE_LLM_INGRESS_CONFIG_FILE"
	liteLLMKeyEnv = "AGENTPLANE_LLM_INGRESS_LITELLM_KEY"
)

type verifiedClaim string

const (
	verifiedNamespace      verifiedClaim = "namespace"
	verifiedServiceAccount verifiedClaim = "service_account"
	verifiedPodName        verifiedClaim = "pod_name"
	verifiedPodUID         verifiedClaim = "pod_uid"
	// An Identity caller has these instead of namespace and service_account.
	verifiedIdentity       verifiedClaim = "identity"
	verifiedIdentityUID    verifiedClaim = "identity_uid"
	verifiedEnvironmentUID verifiedClaim = "environment_uid"
	// Only a delegated central-sampler call has these.
	verifiedSessionID verifiedClaim = "session_id"
	// The provider call the sampler is making, named by headers it sets (see delegatedClaims).
	verifiedStepID    verifiedClaim = "step_id"
	verifiedAttemptID verifiedClaim = "attempt_id"
	verifiedAttemptNo verifiedClaim = "attempt_no"
)

// settingsClaims maps the settings enum to the claim it names.
var settingsClaims = map[llmingressconfig.VerifiedClaim]verifiedClaim{
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_NAMESPACE:       verifiedNamespace,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SERVICE_ACCOUNT: verifiedServiceAccount,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_NAME:        verifiedPodName,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_UID:         verifiedPodUID,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY:        verifiedIdentity,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY_UID:    verifiedIdentityUID,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_ENVIRONMENT_UID: verifiedEnvironmentUID,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID:      verifiedSessionID,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_STEP_ID:         verifiedStepID,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_ATTEMPT_ID:      verifiedAttemptID,
	llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_ATTEMPT_NO:      verifiedAttemptNo,
}

// fieldClaim is the claim field reads.
func fieldClaim(field *llmingressconfig.Field) verifiedClaim {
	return settingsClaims[field.GetClaim()]
}

func claimField(key string, claim llmingressconfig.VerifiedClaim) *llmingressconfig.Field {
	return &llmingressconfig.Field{Key: proto.String(key), Claim: claim.Enum()}
}

func defaultAttribution() *llmingressconfig.Attribution {
	return &llmingressconfig.Attribution{JsonHeaders: []*llmingressconfig.JsonHeader{{
		Name: proto.String("x-litellm-spend-logs-metadata"),
		Fields: []*llmingressconfig.Field{
			claimField("agentplane.namespace", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_NAMESPACE),
			claimField("agentplane.service_account", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SERVICE_ACCOUNT),
			claimField("agentplane.pod_name", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_NAME),
			claimField("agentplane.pod_uid", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_UID),
			claimField("agentplane.identity", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY),
			claimField("agentplane.identity_uid", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY_UID),
			claimField("agentplane.environment_uid", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_ENVIRONMENT_UID),
			claimField("agentplane.session_id", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID),
		},
	}}}
}

// config is the settings file (config.proto) with its attribution default applied, plus the LiteLLM key, which a
// Secret supplies through the environment.
type config struct {
	settings   *llmingressconfig.Settings
	liteLLMKey string
}

// Keep pre-forwarding ConfigMaps restartable during rollout. A present block must
// pass schema validation in full; never fill in missing individual limits.
func legacyForwarding() *llmingressconfig.Forwarding {
	return &llmingressconfig.Forwarding{
		HttpSlots:           proto.Int32(100),
		SlotWaitTimeout:     durationpb.New(5 * time.Second),
		DialTimeout:         durationpb.New(5 * time.Second),
		TlsHandshakeTimeout: durationpb.New(5 * time.Second),
		TcpKeepAlive:        durationpb.New(30 * time.Second),
		WriteTimeout:        durationpb.New(60 * time.Second),
		IdleConnTimeout:     durationpb.New(90 * time.Second),
		MaxIdleConns:        proto.Int32(100),
		MaxIdleConnsPerHost: proto.Int32(20),
	}
}

func loadConfig() (config, error) {
	path, ok := os.LookupEnv(configFileEnv)
	if !ok || strings.TrimSpace(path) == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	settings := &llmingressconfig.Settings{}
	if err := protosettings.Load(path, settings); err != nil {
		return config{}, fmt.Errorf("decode LLM ingress settings file: %w", err)
	}
	if settings.Forwarding == nil {
		settings.Forwarding = legacyForwarding()
	}
	if settings.Attribution == nil {
		settings.Attribution = defaultAttribution()
	}
	c := config{settings: settings, liteLLMKey: os.Getenv(liteLLMKeyEnv)}
	if err := validateConfig(c); err != nil {
		return config{}, err
	}
	return c, nil
}

// validateConfig checks what config.proto cannot express; protosettings.Load has applied the schema's rules.
func validateConfig(c config) error {
	s := c.settings
	for _, callers := range [][]string{s.GetModelConfigServiceCallers(), s.GetCentralSamplerServices()} {
		if err := auth.ValidateServiceCallers(callers); err != nil {
			return err
		}
	}
	if err := identitycache.PeerFromConfig(s.GetPolicyService()).Validate(peertls.LLMIngressURI); err != nil {
		return err
	}
	backend, err := url.Parse(s.GetLitellmUrl())
	if err != nil || (backend.Scheme != "http" && backend.Scheme != "https") || backend.Hostname() == "" ||
		backend.User != nil || backend.RawQuery != "" || backend.Fragment != "" {
		return errors.New("litellm_url must be an http(s) URL without credentials, query, or fragment")
	}
	if c.liteLLMKey == "" {
		return errors.New("litellm_key is required")
	}
	// Output and stripped header names collide case-insensitively at request time; protovalidate-py's CEL lacks
	// lowerAscii, so this check is Go-only.
	attribution := s.GetAttribution()
	names := slices.Clone(attribution.GetStripHeaders())
	for _, header := range attribution.GetJsonHeaders() {
		names = append(names, header.GetName())
	}
	for _, header := range attribution.GetHeaders() {
		names = append(names, header.GetKey())
	}
	seenHeaders := map[string]struct{}{}
	for _, name := range names {
		lower := strings.ToLower(name)
		if _, duplicate := seenHeaders[lower]; duplicate {
			return fmt.Errorf("attribution names header %q more than once", name)
		}
		seenHeaders[lower] = struct{}{}
	}
	return nil
}
