package configuration

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/codexappserver"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/settings"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/session"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	environmentruntimetransport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Configuration is the file contract used by every Environment Runtime deployment. Sandbox
// identity/bootstrap are supplied separately by the Sandbox Controller.
type Configuration struct {
	LogLevel                      *string                                `json:"log_level"`
	Version                       int                                    `json:"version"`
	SessionReconcileConcurrency   *int                                   `json:"session_reconcile_concurrency"`
	StateDir                      string                                 `json:"state_dir"`
	WorkspaceRoot                 *string                                `json:"workspace_root"`
	InitializationCwd             string                                 `json:"initialization_cwd"`
	Control                       EnvironmentRuntimeControlConfiguration `json:"control"`
	Ingress                       Endpoint                               `json:"ingress"`
	ModelConfigTarget             *string                                `json:"model_config_target"`
	PlatformInstructions          string                                 `json:"platform_instructions"`
	EnvironmentRuntimeEnvironment EnvironmentVariables                   `json:"environment_runtime_environment"`
	HarnessEnvironment            *EnvironmentVariables                  `json:"harness_environment"`
	Claude                        *HarnessConfiguration                  `json:"claude"`
	Codex                         *CodexConfiguration                    `json:"codex"`
	Environment                   json.RawMessage                        `json:"environment"`
	CodexReadiness                *CodexReadinessConfiguration           `json:"codex_readiness"`
	DebugCheckpoint               *DebugCheckpointConfiguration          `json:"debug_checkpoint"`
}

const DefaultSessionReconcileConcurrency = 16

type DebugCheckpointConfiguration struct {
	Name      string `json:"name"`
	CommandID string `json:"command_id"`
}

type CodexReadinessConfiguration struct {
	ExecServerReadyTimeoutMS      *int64 `json:"exec_server_ready_timeout_ms"`
	ExecServerProbeTimeoutMS      *int64 `json:"exec_server_probe_timeout_ms"`
	ExecServerProbeIntervalMS     *int64 `json:"exec_server_probe_interval_ms"`
	ExecServerDependencyTimeoutMS *int64 `json:"exec_server_dependency_timeout_ms"`
	AppServerStartTimeoutMS       *int64 `json:"app_server_start_timeout_ms"`
	AppServerInitializeTimeoutMS  *int64 `json:"app_server_initialize_timeout_ms"`
}

const maxGoDurationMilliseconds = int64(1<<63-1) / int64(time.Millisecond)

func durationMilliseconds(name string, value *int64) (time.Duration, error) {
	if value == nil {
		return 0, nil
	}
	if *value <= 0 || *value > maxGoDurationMilliseconds {
		return 0, fmt.Errorf("codex_readiness.%s must be a positive millisecond value representable by time.Duration", name)
	}
	return time.Duration(*value) * time.Millisecond, nil
}

func (c *CodexReadinessConfiguration) resolve() (backend.Readiness, codexappserver.Readiness, error) {
	if c == nil {
		c = &CodexReadinessConfiguration{}
	}
	execReadiness := backend.Readiness{}
	appReadiness := codexappserver.Readiness{}
	var err error
	if execReadiness.Timeout, err = durationMilliseconds("exec_server_ready_timeout_ms", c.ExecServerReadyTimeoutMS); err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	if execReadiness.ProbeTimeout, err = durationMilliseconds("exec_server_probe_timeout_ms", c.ExecServerProbeTimeoutMS); err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	if execReadiness.ProbeInterval, err = durationMilliseconds("exec_server_probe_interval_ms", c.ExecServerProbeIntervalMS); err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	if appReadiness.ExecServerDependencyTimeout, err = durationMilliseconds("exec_server_dependency_timeout_ms", c.ExecServerDependencyTimeoutMS); err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	if appReadiness.StartupTimeout, err = durationMilliseconds("app_server_start_timeout_ms", c.AppServerStartTimeoutMS); err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	if appReadiness.InitializeTimeout, err = durationMilliseconds("app_server_initialize_timeout_ms", c.AppServerInitializeTimeoutMS); err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	execReadiness, err = execReadiness.Resolve()
	if err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	appReadiness, err = appReadiness.Resolve()
	if err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	return execReadiness, appReadiness, nil
}

type EnvironmentVariables struct {
	Inherit []string          `json:"inherit"`
	Values  map[string]string `json:"values"`
}

func (e EnvironmentVariables) resolve(environ map[string]string) (map[string]string, error) {
	child := map[string]string{}
	for _, name := range e.Inherit {
		if err := validateEnvironmentName(name); err != nil {
			return nil, err
		}
		if value, ok := environ[name]; ok {
			child[name] = value
		} else {
			zap.L().Warn("inherited variable is absent from Environment Runtime environment", zap.String("name", name))
		}
	}
	for name, value := range e.Values {
		if err := validateEnvironmentName(name); err != nil {
			return nil, err
		}
		if strings.ContainsRune(value, 0) {
			return nil, fmt.Errorf("environment value %s contains NUL", name)
		}
		child[name] = value
	}
	return child, nil
}

func validateEnvironmentName(name string) error {
	if name == "" || strings.ContainsAny(name, "=\x00") {
		return errors.New("environment names must be nonempty and contain neither '=' nor NUL")
	}
	return nil
}

type CodexConfiguration struct {
	HarnessConfiguration
	// TODO: Consider folding this into `Config`. It is not a Codex config key but an `initialize` handshake
	// capability (`optOutNotificationMethods`), so `Config` would need Agentplane-owned keys for it.
	TurnDiffNotifications bool `json:"turn_diff_notifications"`
	// Config holds Codex config keys, dotted paths to scalars or arrays of scalars, passed to the shared
	// app-server as `-c` overrides. Keys Agentplane sets itself are rejected.
	Config map[string]any `json:"config"`
}

type HarnessConfiguration struct {
	Binary   string `json:"binary"`
	BaseURL  string `json:"base_url"`
	TokenEnv string `json:"token_env"`
}

func (h *HarnessConfiguration) resolve(environ map[string]string) (*harness.LaunchConfig, error) {
	if h == nil {
		return nil, nil
	}
	if !filepath.IsAbs(h.Binary) {
		return nil, errors.New("harness executable must be absolute")
	}
	u, err := url.Parse(h.BaseURL)
	if err != nil {
		return nil, err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("provider URL must be absolute HTTP(S) without credentials, query or fragment")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("invalid provider URL port")
		}
	}
	if err := validateEnvironmentName(h.TokenEnv); err != nil {
		return nil, err
	}
	token := environ[h.TokenEnv]
	if token == "" {
		return nil, fmt.Errorf("provider token environment %s is required", h.TokenEnv)
	}
	return &harness.LaunchConfig{Binary: h.Binary, BaseURL: strings.TrimRight(h.BaseURL, "/"), Token: token}, nil
}

type ExecutorConfiguration struct {
	Shell          *backend.Shell             `json:"shell"`
	URL            string                     `json:"url"`
	Owner          executorOwnerConfiguration `json:"owner"`
	Implementation string                     `json:"implementation"`
	Placement      string                     `json:"placement"`
	Limits         json.RawMessage            `json:"limits"`
}

type executorOwnerConfiguration struct {
	Kind   backend.Owner   `json:"kind"`
	Socket json.RawMessage `json:"socket"`
}

type PID1EnvironmentConfiguration struct {
	Supervision string                 `json:"supervision"`
	Executor    *ExecutorConfiguration `json:"executor"`
}

type SystemdEnvironmentConfiguration struct {
	Supervision      string                 `json:"supervision"`
	Resources        guestResources         `json:"resources"`
	ConsoleAutologin bool                   `json:"console_autologin"`
	AgentUID         uint32                 `json:"agent_uid"`
	AgentGID         uint32                 `json:"agent_gid"`
	BlockDevices     []string               `json:"block_devices"`
	Executor         *ExecutorConfiguration `json:"executor"`
}

func (v SystemdEnvironmentConfiguration) launcher(slice string, aggregate, process supervision.ResourceLimits) *supervision.SystemdLauncher {
	return &supervision.SystemdLauncher{Slice: slice, AgentUID: v.AgentUID, AgentGID: v.AgentGID, BlockDevices: v.BlockDevices, AggregateLimits: aggregate, ProcessLimits: process}
}

func configureExecutionLimits(executor *backend.Config, raw json.RawMessage) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if executor.Implementation == "codex" {
		return errors.New("execution limits require the native implementation")
	}
	if _, err := settings.Parse(string(raw)); err != nil {
		return fmt.Errorf("execution limits: %w", err)
	}
	executor.LimitsJSON = string(raw)
	return nil
}

func (config *ExecutorConfiguration) resolve(vm *SystemdEnvironmentConfiguration) (*backend.Config, error) {
	if config == nil {
		return nil, nil
	}
	implementation, err := backend.ResolveImplementation(config.Implementation)
	if err != nil {
		return nil, err
	}
	if implementation == backend.ImplementationNative && config.Shell == nil {
		return nil, errors.New("executor shell is required for the native implementation")
	}
	if implementation == backend.ImplementationCodex && config.Shell != nil {
		return nil, errors.New("executor shell is configurable only for the native implementation")
	}
	out := &backend.Config{
		URL: config.URL, Owner: config.Owner.Kind, Implementation: config.Implementation, Placement: config.Placement, Shell: config.Shell,
	}
	switch out.Owner {
	case backend.OwnerCompanion:
		if vm != nil {
			return nil, errors.New("systemd environment supervision requires a systemd executor owner")
		}
		if err := json.Unmarshal(config.Owner.Socket, &out.ContainerSocket); err != nil || !filepath.IsAbs(out.ContainerSocket) {
			return nil, errors.New("companion executor owner requires an absolute ownership socket")
		}
	case backend.OwnerSystemd:
		if vm == nil {
			return nil, errors.New("PID 1 environment supervision requires a companion executor owner")
		}
		if len(config.Owner.Socket) != 0 {
			return nil, errors.New("a systemd executor owner cannot specify a companion socket")
		}
		out.Launcher = vm.launcher(supervision.ExecutorSlice, *vm.Resources.Executor, *vm.Resources.Executor)
	default:
		return nil, errors.New("executor owner must explicitly select companion or systemd")
	}
	switch out.Placement {
	case backend.PlacementDirect:
	case backend.PlacementSystemd:
		if out.Owner != backend.OwnerSystemd || out.Implementation == backend.ImplementationCodex {
			return nil, errors.New("systemd executor placement requires a native executor with a systemd owner")
		}
		out.WorkloadLauncher = vm.launcher(supervision.CommandSlice, *vm.Resources.ExecutorWorkload, supervision.ResourceLimits{})
	default:
		return nil, errors.New("executor placement must explicitly select direct or systemd")
	}
	if err := configureExecutionLimits(out, config.Limits); err != nil {
		return nil, err
	}
	return out, nil
}

// The environment selects supervision and supplies the resources an executor owner can use.
func (f Configuration) resolveEnvironment() (*supervision.SystemdLauncher, *backend.Config, *SystemdEnvironmentConfiguration, string, error) {
	var tag struct {
		Supervision string `json:"supervision"`
	}
	if err := json.Unmarshal(f.Environment, &tag); err != nil {
		return nil, nil, nil, "", fmt.Errorf("environment is required: %w", err)
	}
	var launcher *supervision.SystemdLauncher
	var executorConfig *ExecutorConfiguration
	var vm *SystemdEnvironmentConfiguration
	switch tag.Supervision {
	case "pid1":
		var pod PID1EnvironmentConfiguration
		if err := decodeStrict(f.Environment, &pod); err != nil {
			return nil, nil, nil, "", err
		}
		executorConfig = pod.Executor
	case "systemd":
		vm = &SystemdEnvironmentConfiguration{}
		if err := decodeStrict(f.Environment, vm); err != nil {
			return nil, nil, nil, "", err
		}
		if err := vm.Resources.Validate(); err != nil {
			return nil, nil, nil, "", err
		}
		if vm.AgentUID == 0 || vm.AgentGID == 0 || len(vm.BlockDevices) == 0 {
			return nil, nil, nil, "", errors.New("systemd supervision requires non-root UID/GID and block devices")
		}
		for _, path := range vm.BlockDevices {
			if !filepath.IsAbs(path) {
				return nil, nil, nil, "", errors.New("block device path must be absolute")
			}
		}
		launcher = vm.launcher(supervision.WorkloadSlice, vm.Resources.Aggregate, vm.Resources.Process)
		if (vm.Executor == nil) != (vm.Resources.Executor == nil) {
			return nil, nil, nil, "", errors.New("executor endpoint and resource budget must be supplied together")
		}
		systemdPlacement := vm.Executor != nil && vm.Executor.Placement == backend.PlacementSystemd
		if systemdPlacement != (vm.Resources.ExecutorWorkload != nil) {
			return nil, nil, nil, "", errors.New("systemd executor placement and executor workload budget must be supplied together")
		}
		executorConfig = vm.Executor
	default:
		return nil, nil, nil, "", fmt.Errorf("environment supervision must explicitly select pid1 or systemd, got %q", tag.Supervision)
	}
	executor, err := executorConfig.resolve(vm)
	if err != nil {
		return nil, nil, nil, "", err
	}
	if executor != nil {
		if f.Codex == nil {
			return nil, nil, nil, "", errors.New("executor requires Codex")
		}
		if err := executor.Validate(launcher); err != nil {
			return nil, nil, nil, "", err
		}
	}
	return launcher, executor, vm, tag.Supervision, nil
}

func readConfiguration(path string) (Configuration, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Configuration{}, err
	}
	var file Configuration
	if err := decodeStrict(data, &file); err != nil {
		return Configuration{}, fmt.Errorf("invalid Environment Runtime configuration: %w", err)
	}
	if file.Version != 3 {
		return Configuration{}, errors.New("Environment Runtime configuration version must be 3")
	}
	return file, nil
}

// Load validates and composes template policy, the image's explicitly
// inherited environment, and controller-owned launch data before opening state.
func Load(path, launchPath string) (Resolved, Endpoint, error) {
	config, ingress, environment, err := load(path, launchPath)
	if err != nil {
		return Resolved{}, Endpoint{}, err
	}
	if err := ValidateControlIdentity(config.Control, config.Launch.Sandbox); err != nil {
		return Resolved{}, Endpoint{}, err
	}
	for name, value := range environment {
		if err := os.Setenv(name, value); err != nil {
			return Resolved{}, Endpoint{}, err
		}
	}
	return config, ingress, nil
}

func load(path, launchPath string) (Resolved, Endpoint, map[string]string, error) {
	file, err := readConfiguration(path)
	if err != nil {
		return Resolved{}, Endpoint{}, nil, err
	}
	config, environment, err := file.compose(launchPath)
	return config, file.Ingress, environment, err
}

func validHostPort(address string) bool {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.Atoi(port)
	return err == nil && host != "" && portErr == nil && number >= 1 && number <= 65535
}

func (f Configuration) compose(launchPath string) (Resolved, map[string]string, error) {
	logLevel := zapcore.InfoLevel
	if f.LogLevel != nil {
		switch *f.LogLevel {
		case "debug", "info", "warn", "error":
			if err := logLevel.UnmarshalText([]byte(*f.LogLevel)); err != nil {
				return Resolved{}, nil, err
			}
		default:
			return Resolved{}, nil, errors.New("log_level must be debug, info, warn or error")
		}
	}
	sessionReconcileConcurrency := DefaultSessionReconcileConcurrency
	if f.SessionReconcileConcurrency != nil {
		if *f.SessionReconcileConcurrency <= 0 {
			return Resolved{}, nil, errors.New("session_reconcile_concurrency must be positive")
		}
		sessionReconcileConcurrency = *f.SessionReconcileConcurrency
	}
	if !filepath.IsAbs(f.StateDir) || !filepath.IsAbs(f.InitializationCwd) || (f.WorkspaceRoot != nil && !filepath.IsAbs(*f.WorkspaceRoot)) {
		return Resolved{}, nil, errors.New("state, initialization and configured workspace paths must be absolute")
	}
	if err := f.Control.Security.Validate(); err != nil {
		return Resolved{}, nil, fmt.Errorf("control.security: %w", err)
	}
	if !validHostPort(f.Control.ListenAddress) {
		return Resolved{}, nil, errors.New("control.listen_address must be a valid host:port")
	}
	if f.Ingress.Target == "" || (f.Ingress.SVID == nil && f.Ingress.Bearer == "") {
		return Resolved{}, nil, errors.New("invalid ingress endpoint")
	}
	if secured := f.Ingress.SVID; secured != nil {
		if f.Ingress.Bearer != "" || secured.ServerURI != environmentruntimetransport.HistoryIngressURI {
			return Resolved{}, nil, errors.New("SVID ingress requires the History ingress URI and no bearer")
		}
		if !validHostPort(secured.ProxyAddress) {
			return Resolved{}, nil, errors.New("SVID ingress proxy_address must be host:port")
		}
		if f.Control.Security.Mode != environmentruntimetransport.MutualTLS {
			return Resolved{}, nil, errors.New("SVID ingress requires Runtime mTLS credentials")
		}
	}
	endpoints := map[string]string{"ingress": f.Ingress.Target}
	if f.ModelConfigTarget != nil {
		endpoints["model_config_target"] = *f.ModelConfigTarget
	}
	for name, target := range endpoints {
		if !validHostPort(target) {
			return Resolved{}, nil, fmt.Errorf("invalid %s endpoint", name)
		}
	}
	platformInstructions := strings.TrimSpace(f.PlatformInstructions)
	if platformInstructions == "" {
		return Resolved{}, nil, errors.New("platform instructions must be nonempty")
	}
	environ := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		environ[key] = value
	}
	environment, err := f.EnvironmentRuntimeEnvironment.resolve(environ)
	if err != nil {
		return Resolved{}, nil, err
	}
	maps.Copy(environ, environment)
	if f.HarnessEnvironment == nil {
		return Resolved{}, nil, errors.New("harness_environment is required")
	}
	child, err := f.HarnessEnvironment.resolve(environ)
	if err != nil {
		return Resolved{}, nil, err
	}
	if _, ok := child["CODEX_EXEC_SERVER_URL"]; ok {
		return Resolved{}, nil, errors.New("CODEX_EXEC_SERVER_URL is owned by Environment Runtime executor configuration")
	}
	claude, err := f.Claude.resolve(environ)
	if err != nil {
		return Resolved{}, nil, err
	}
	var codex *harness.LaunchConfig
	var turnDiffNotifications bool
	var codexConfig map[string]any
	if f.Codex != nil {
		codex, err = f.Codex.HarnessConfiguration.resolve(environ)
		if err != nil {
			return Resolved{}, nil, err
		}
		if err := codexappserver.ValidateConfig(f.Codex.Config); err != nil {
			return Resolved{}, nil, err
		}
		codexConfig = f.Codex.Config
		turnDiffNotifications = f.Codex.TurnDiffNotifications
	}
	launcher, executor, _, supervisionMode, err := f.resolveEnvironment()
	if err != nil {
		return Resolved{}, nil, err
	}
	execReadiness, appReadiness, err := f.CodexReadiness.resolve()
	if err != nil {
		return Resolved{}, nil, err
	}
	if executor != nil {
		executor.Readiness = execReadiness
	}
	launchBytes, err := os.ReadFile(launchPath)
	if err != nil {
		return Resolved{}, nil, err
	}
	var launch SandboxLaunch
	if err := decodeStrict(launchBytes, &launch); err != nil {
		return Resolved{}, nil, err
	}
	if launch.Sandbox.Namespace == "" || launch.Sandbox.Name == "" || launch.Sandbox.UID == "" || (launch.Bootstrap != nil && *launch.Bootstrap == "") {
		return Resolved{}, nil, errors.New("Sandbox namespace, name, UID and nonempty optional bootstrap are required")
	}
	storeUID, err := os.ReadFile(launchPath + ".harness-store-uid")
	if err == nil {
		if !canonicaluuid.Valid(string(storeUID)) {
			return Resolved{}, nil, errors.New("invalid HarnessStore Volume UID")
		}
		launch.HarnessStoreUID = string(storeUID)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Resolved{}, nil, err
	}
	launch.PlatformInstructions = platformInstructions
	config := Resolved{
		LogLevel:                    logLevel,
		Control:                     f.Control,
		StateDir:                    f.StateDir,
		SessionReconcileConcurrency: sessionReconcileConcurrency,
		InitializationCwd:           f.InitializationCwd,
		Launch:                      launch,
		HarnessEnvironment:          child,
		ModelConfigTarget:           f.ModelConfigTarget,
		Claude:                      claude,
		Codex:                       codex,
		CodexTurnDiffNotifications:  turnDiffNotifications,
		CodexConfig:                 codexConfig,
		SystemdLauncher:             launcher,
		Supervision:                 supervisionMode,
		ExecutionBackend:            executor,
		CodexAppServerReadiness:     appReadiness,
	}
	if f.WorkspaceRoot != nil {
		config.WorkspaceRoot = *f.WorkspaceRoot
	}
	if f.DebugCheckpoint != nil {
		if f.DebugCheckpoint.Name == "" || f.DebugCheckpoint.CommandID == "" {
			return Resolved{}, nil, errors.New("checkpoint name and command ID must be nonempty")
		}
		config.DebugCheckpoint = &session.DebugCheckpointConfig{Name: f.DebugCheckpoint.Name, CommandID: f.DebugCheckpoint.CommandID}
	}
	return config, environment, nil
}
