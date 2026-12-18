package configuration

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/codexappserver"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/settings"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/session"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	environmentruntimetransport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	loglevelpb "github.com/agentydragon/ducktape/agentplane/proto/loglevel"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const DefaultSessionReconcileConcurrency = 16

// Zero (an omitted window) keeps the component's default.
func resolveReadiness(c *envconfig.CodexReadiness) (backend.Readiness, codexappserver.Readiness, error) {
	execReadiness, err := backend.Readiness{
		Timeout:       protosettings.Duration(c.GetExecServerReadyTimeout(), c.GetExecServerReadyTimeoutMs(), time.Millisecond),
		ProbeTimeout:  protosettings.Duration(c.GetExecServerProbeTimeout(), c.GetExecServerProbeTimeoutMs(), time.Millisecond),
		ProbeInterval: protosettings.Duration(c.GetExecServerProbeInterval(), c.GetExecServerProbeIntervalMs(), time.Millisecond),
	}.Resolve()
	if err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	appReadiness, err := codexappserver.Readiness{
		ExecServerDependencyTimeout: protosettings.Duration(c.GetExecServerDependencyTimeout(), c.GetExecServerDependencyTimeoutMs(), time.Millisecond),
		StartupTimeout:              protosettings.Duration(c.GetAppServerStartTimeout(), c.GetAppServerStartTimeoutMs(), time.Millisecond),
		InitializeTimeout:           protosettings.Duration(c.GetAppServerInitializeTimeout(), c.GetAppServerInitializeTimeoutMs(), time.Millisecond),
	}.Resolve()
	if err != nil {
		return backend.Readiness{}, codexappserver.Readiness{}, err
	}
	return execReadiness, appReadiness, nil
}

func resolveVariables(e *envconfig.EnvironmentVariables, environ map[string]string) map[string]string {
	child := map[string]string{}
	for _, name := range e.GetInherit() {
		if value, ok := environ[name]; ok {
			child[name] = value
		} else {
			zap.L().Warn("inherited variable is absent from Environment Runtime environment", zap.String("name", name))
		}
	}
	maps.Copy(child, e.GetValues())
	return child
}

func resolveHarness(binary, baseURL, tokenEnv string, environ map[string]string) (*harness.LaunchConfig, error) {
	u, err := url.Parse(baseURL)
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
	token := environ[tokenEnv]
	if token == "" {
		return nil, fmt.Errorf("provider token environment %s is required", tokenEnv)
	}
	return &harness.LaunchConfig{Binary: binary, BaseURL: strings.TrimRight(baseURL, "/"), Token: token}, nil
}

func launcher(vm *envconfig.Environment, slice string, aggregate, process supervision.ResourceLimits) *supervision.SystemdLauncher {
	return &supervision.SystemdLauncher{Slice: slice, AgentUID: vm.GetAgentUid(), AgentGID: vm.GetAgentGid(), BlockDevices: vm.GetBlockDevices(), AggregateLimits: aggregate, ProcessLimits: process}
}

// resourceLimits is a budget in the systemd launcher's type.
func resourceLimits(limits *envconfig.ResourceLimits) supervision.ResourceLimits {
	return supervision.ResourceLimits{
		CPUQuotaMicros: int64(limits.GetCpuQuotaMicros()), MemoryMaxBytes: limits.GetMemoryMaxBytes(), PidsMax: int64(limits.GetPidsMax()),
		ReadBPS: uint64(limits.GetReadBps()), WriteBPS: uint64(limits.GetWriteBps()),
		ReadIOPS: uint64(limits.GetReadIops()), WriteIOPS: uint64(limits.GetWriteIops()),
	}
}

// executorOwner reads the companion/systemd oneof, else the deprecated kind string and flat socket.
// CLEANUP(added 2026-12-17): read the oneof alone once kind and socket are reserved.
func executorOwner(owner *envconfig.ExecutorOwner) (backend.Owner, string) {
	switch {
	case owner.GetCompanion() != nil:
		return backend.OwnerCompanion, owner.GetCompanion().GetSocket()
	case owner.GetSystemd() != nil:
		return backend.OwnerSystemd, ""
	default:
		return backend.Owner(owner.GetKind()), owner.GetSocket()
	}
}

// resolveExecutor composes the executor backend; vm is nil under PID 1 supervision. The schema already pairs each
// owner with its supervision and each placement with its owner and budget.
func resolveExecutor(config *envconfig.Executor, vm *envconfig.Environment) (*backend.Config, error) {
	if config == nil {
		return nil, nil
	}
	owner, socket := executorOwner(config.GetOwner())
	out := &backend.Config{
		URL: config.GetUrl(), Owner: owner, Implementation: config.GetImplementation(),
		Placement: config.GetPlacement(), ContainerSocket: socket,
	}
	if shell := config.GetShell(); shell != nil {
		out.Shell = &backend.Shell{Name: shell.GetName(), Path: shell.GetPath()}
	}
	if vm != nil {
		budget := resourceLimits(vm.GetResources().GetExecutor())
		out.Launcher = launcher(vm, supervision.ExecutorSlice, budget, budget)
		if out.Placement == backend.PlacementSystemd {
			out.WorkloadLauncher = launcher(vm, supervision.CommandSlice, resourceLimits(vm.GetResources().GetExecutorWorkload()), supervision.ResourceLimits{})
		}
	}
	if limits := config.GetLimits(); limits != nil {
		// The execution service decodes the block with its own JSON types.
		raw, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(legacyRetention(limits))
		if err != nil {
			return nil, err
		}
		if _, err := settings.Parse(string(raw)); err != nil {
			return nil, fmt.Errorf("execution limits: %w", err)
		}
		out.LimitsJSON = string(raw)
	}
	return out, nil
}

// legacyRetention moves native retention Durations into the *_seconds fields the executor's JSON types read; the
// schema holds them to whole seconds within int32.
// CLEANUP(added 2026-12-16): drop once the executor reads the Duration fields (duration contract PRs).
func legacyRetention(limits *envconfig.ExecutionLimits) *envconfig.ExecutionLimits {
	native := limits.GetNative()
	if native.GetSessionRetention() == nil && native.GetProcessRetention() == nil {
		return limits
	}
	out := proto.CloneOf(limits)
	if retention := out.GetNative().GetSessionRetention(); retention != nil {
		out.GetNative().SessionRetentionSeconds = proto.Int32(int32(retention.GetSeconds()))
		out.GetNative().SessionRetention = nil
	}
	if retention := out.GetNative().GetProcessRetention(); retention != nil {
		out.GetNative().ProcessRetentionSeconds = proto.Int32(int32(retention.GetSeconds()))
		out.GetNative().ProcessRetention = nil
	}
	return out
}

// resolveEnvironment selects supervision and supplies the resources an executor owner can use. The returned
// environment is the VM's, nil under PID 1 supervision.
func resolveEnvironment(f *envconfig.Configuration) (*supervision.SystemdLauncher, *backend.Config, *envconfig.Environment, error) {
	var systemdLauncher *supervision.SystemdLauncher
	var vm *envconfig.Environment
	if f.GetEnvironment().GetSupervision() == "systemd" {
		vm = f.GetEnvironment()
		if err := validateGuestResources(vm.GetResources()); err != nil {
			return nil, nil, nil, err
		}
		systemdLauncher = launcher(vm, supervision.WorkloadSlice, resourceLimits(vm.GetResources().GetAggregate()), resourceLimits(vm.GetResources().GetProcess()))
	}
	executor, err := resolveExecutor(f.GetEnvironment().GetExecutor(), vm)
	if err != nil {
		return nil, nil, nil, err
	}
	if executor != nil {
		if err := executor.Validate(systemdLauncher); err != nil {
			return nil, nil, nil, err
		}
	}
	return systemdLauncher, executor, vm, nil
}

func readConfiguration(path string) (*envconfig.Configuration, error) {
	file := &envconfig.Configuration{}
	if err := protosettings.Load(path, file); err != nil {
		return nil, fmt.Errorf("invalid Environment Runtime configuration: %w", err)
	}
	return file, nil
}

// Load validates and composes template policy, the image's explicitly
// inherited environment, and controller-owned launch data before opening state.
func Load(path, launchPath string) (Resolved, *envconfig.Endpoint, error) {
	config, ingress, environment, err := load(path, launchPath)
	if err != nil {
		return Resolved{}, nil, err
	}
	if err := ValidateControlIdentity(config.Control, config.Launch.GetSandbox()); err != nil {
		return Resolved{}, nil, err
	}
	for name, value := range environment {
		if err := os.Setenv(name, value); err != nil {
			return Resolved{}, nil, err
		}
	}
	return config, ingress, nil
}

func load(path, launchPath string) (Resolved, *envconfig.Endpoint, map[string]string, error) {
	file, err := readConfiguration(path)
	if err != nil {
		return Resolved{}, nil, nil, err
	}
	config, environment, err := compose(file, launchPath)
	return config, file.GetIngress(), environment, err
}

func validHostPort(address string) bool {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.Atoi(port)
	return err == nil && host != "" && portErr == nil && number >= 1 && number <= 65535
}

func compose(f *envconfig.Configuration, launchPath string) (Resolved, map[string]string, error) {
	logLevel, err := runtimeLogLevel(f)
	if err != nil {
		return Resolved{}, nil, err
	}
	sessionReconcileConcurrency := DefaultSessionReconcileConcurrency
	if f.SessionReconcileConcurrency != nil {
		sessionReconcileConcurrency = int(f.GetSessionReconcileConcurrency())
	}
	if err := environmentruntimetransport.SecurityFromConfig(f.GetControl().GetSecurity()).Validate(); err != nil {
		return Resolved{}, nil, fmt.Errorf("control.security: %w", err)
	}
	if !validHostPort(f.GetControl().GetListenAddress()) {
		return Resolved{}, nil, errors.New("control.listen_address must be a valid host:port")
	}
	if secured := f.GetIngress().GetSvid(); secured != nil && !validHostPort(secured.GetProxyAddress()) {
		return Resolved{}, nil, errors.New("SVID ingress proxy_address must be host:port")
	}
	endpoints := map[string]string{"ingress": f.GetIngress().GetTarget()}
	if f.ModelConfigTarget != nil {
		endpoints["model_config_target"] = f.GetModelConfigTarget()
	}
	for name, target := range endpoints {
		if !validHostPort(target) {
			return Resolved{}, nil, fmt.Errorf("invalid %s endpoint", name)
		}
	}
	platformInstructions := strings.TrimSpace(f.GetPlatformInstructions())
	if platformInstructions == "" {
		return Resolved{}, nil, errors.New("platform instructions must be nonempty")
	}
	environ := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		environ[key] = value
	}
	environment := resolveVariables(f.GetEnvironmentRuntimeEnvironment(), environ)
	maps.Copy(environ, environment)
	child := resolveVariables(f.GetHarnessEnvironment(), environ)
	if _, ok := child["CODEX_EXEC_SERVER_URL"]; ok {
		return Resolved{}, nil, errors.New("CODEX_EXEC_SERVER_URL is owned by Environment Runtime executor configuration")
	}
	var claude, codex *harness.LaunchConfig
	if c := f.GetClaude(); c != nil {
		if claude, err = resolveHarness(c.GetBinary(), c.GetBaseUrl(), c.GetTokenEnv(), environ); err != nil {
			return Resolved{}, nil, err
		}
	}
	var codexConfig map[string]any
	if c := f.GetCodex(); c != nil {
		if codex, err = resolveHarness(c.GetBinary(), c.GetBaseUrl(), c.GetTokenEnv(), environ); err != nil {
			return Resolved{}, nil, err
		}
		if len(c.GetConfig()) != 0 {
			codexConfig = make(map[string]any, len(c.GetConfig()))
			for key, value := range c.GetConfig() {
				codexConfig[key] = value.AsInterface()
			}
		}
		if err := codexappserver.ValidateConfig(codexConfig); err != nil {
			return Resolved{}, nil, err
		}
	}
	systemdLauncher, executor, _, err := resolveEnvironment(f)
	if err != nil {
		return Resolved{}, nil, err
	}
	execReadiness, appReadiness, err := resolveReadiness(f.GetCodexReadiness())
	if err != nil {
		return Resolved{}, nil, err
	}
	if executor != nil {
		executor.Readiness = execReadiness
	}
	launch := &envconfig.Launch{}
	if err := protosettings.Load(launchPath, launch); err != nil {
		return Resolved{}, nil, fmt.Errorf("invalid Sandbox launch file: %w", err)
	}
	var harnessStoreUID string
	storeUID, err := os.ReadFile(launchPath + ".harness-store-uid")
	if err == nil {
		if !canonicaluuid.Valid(string(storeUID)) {
			return Resolved{}, nil, errors.New("invalid HarnessStore Volume UID")
		}
		harnessStoreUID = string(storeUID)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Resolved{}, nil, err
	}
	config := Resolved{
		LogLevel:                    logLevel,
		Control:                     f.GetControl(),
		StateDir:                    f.GetStateDir(),
		SessionReconcileConcurrency: sessionReconcileConcurrency,
		InitializationCwd:           f.GetInitializationCwd(),
		WorkspaceRoot:               f.GetWorkspaceRoot(),
		Launch:                      launch,
		HarnessStoreUID:             harnessStoreUID,
		PlatformInstructions:        platformInstructions,
		HarnessEnvironment:          child,
		ModelConfigTarget:           f.ModelConfigTarget,
		Claude:                      claude,
		Codex:                       codex,
		CodexTurnDiffNotifications:  f.GetCodex().GetTurnDiffNotifications(),
		CodexConfig:                 codexConfig,
		SystemdLauncher:             systemdLauncher,
		Supervision:                 f.GetEnvironment().GetSupervision(),
		ExecutionBackend:            executor,
		CodexAppServerReadiness:     appReadiness,
	}
	if checkpoint := f.GetDebugCheckpoint(); checkpoint != nil {
		config.DebugCheckpoint = &session.DebugCheckpointConfig{Name: checkpoint.GetName(), CommandID: checkpoint.GetCommandId()}
	}
	return config, environment, nil
}

var zapLevels = map[loglevelpb.LogLevel]zapcore.Level{
	loglevelpb.LogLevel_LOG_LEVEL_DEBUG:   zapcore.DebugLevel,
	loglevelpb.LogLevel_LOG_LEVEL_INFO:    zapcore.InfoLevel,
	loglevelpb.LogLevel_LOG_LEVEL_WARNING: zapcore.WarnLevel,
	loglevelpb.LogLevel_LOG_LEVEL_ERROR:   zapcore.ErrorLevel,
}

// runtimeLogLevel reads runtime_log_level, else the deprecated log_level string; omitted is INFO.
// CLEANUP(added 2026-12-17): read runtime_log_level alone once log_level is reserved.
func runtimeLogLevel(f *envconfig.Configuration) (zapcore.Level, error) {
	if level, ok := zapLevels[f.GetRuntimeLogLevel()]; ok {
		return level, nil
	}
	level := zapcore.InfoLevel
	if f.LogLevel != nil {
		if err := level.UnmarshalText([]byte(f.GetLogLevel())); err != nil {
			return level, err
		}
	}
	return level, nil
}
