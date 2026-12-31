package backend

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	executorcontrol "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/companion/control"
	controlpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/companion/control/controlpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	"github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/sethvargo/go-retry"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

const healthInterval = 5 * time.Second

// HealthPolicy bounds consecutive failed probes during a live execution service.
type HealthPolicy struct {
	FailureWindow, ProbeTimeout time.Duration
}

func HealthPolicyFromProto(config *envconfig.ExecutorHealth) HealthPolicy {
	return HealthPolicy{FailureWindow: config.GetFailureWindow().AsDuration(), ProbeTimeout: config.GetProbeTimeout().AsDuration()}
}

func (p HealthPolicy) Resolve() HealthPolicy {
	// CLEANUP(added 2026-12-31): Remove when the Pod and VM Runtime ConfigMaps and test writers supply executor.health.
	// The former three-failure threshold sampled at 0, 5, and 10 seconds from the first failed probe.
	return HealthPolicy{FailureWindow: cmp.Or(p.FailureWindow, 2*healthInterval), ProbeTimeout: cmp.Or(p.ProbeTimeout, 3*time.Second)}
}

// ShutdownPolicy bounds process stop and the proof of a completed fence.
type ShutdownPolicy struct {
	FenceTimeout, StopGrace time.Duration
}

func ShutdownPolicyFromProto(config *envconfig.ExecutorShutdown) ShutdownPolicy {
	return ShutdownPolicy{FenceTimeout: config.GetFenceTimeout().AsDuration(), StopGrace: config.GetStopGrace().AsDuration()}
}

func (p ShutdownPolicy) Resolve() ShutdownPolicy {
	// CLEANUP(added 2026-12-31): Remove when the Pod and VM Runtime ConfigMaps and test writers supply executor.shutdown.
	return ShutdownPolicy{FenceTimeout: cmp.Or(p.FenceTimeout, 90*time.Second), StopGrace: cmp.Or(p.StopGrace, 5*time.Second)}
}

func (p ShutdownPolicy) Validate() error {
	if p.StopGrace <= 0 || p.StopGrace >= p.Companion().FenceTimeout {
		return errors.New("executor stop grace must be positive and less than one third of the fence timeout")
	}
	return nil
}

// Companion reserves two thirds of the outer deadline for observing the new pod owner
// generation or for whole-namespace teardown if the in-container fence fails.
func (p ShutdownPolicy) Companion() ShutdownPolicy {
	p.FenceTimeout /= 3
	return p
}

func (p ShutdownPolicy) Proto() *envconfig.ExecutorShutdown {
	return &envconfig.ExecutorShutdown{FenceTimeout: durationpb.New(p.FenceTimeout), StopGrace: durationpb.New(p.StopGrace)}
}

type (
	Start func(context.Context) (*supervision.Instance, error)
	Probe func(context.Context) error
)

// Readiness contains the independently configurable executor startup windows.
type Readiness struct {
	Timeout       time.Duration
	ProbeTimeout  time.Duration
	ProbeInterval time.Duration
}

// Resolve supplies defaults for omitted windows and rejects invalid direct Go configuration.
func (r Readiness) Resolve() (Readiness, error) {
	switch {
	case r.Timeout < 0:
		return Readiness{}, errors.New("execution backend readiness timeout must be positive")
	case r.ProbeTimeout < 0:
		return Readiness{}, errors.New("execution backend readiness probe timeout must be positive")
	case r.ProbeInterval < 0:
		return Readiness{}, errors.New("execution backend readiness probe interval must be positive")
	}
	r.Timeout = cmp.Or(r.Timeout, 20*time.Second)
	r.ProbeTimeout = cmp.Or(r.ProbeTimeout, 2*time.Second)
	r.ProbeInterval = cmp.Or(r.ProbeInterval, 100*time.Millisecond)
	return r, nil
}

// ErrExecutionBackendLost marks an established executor that stopped or became
// unhealthy. It is only a diagnostic; the caller must still prove the backend's
// process domain was fenced before treating the loss as recoverable.
var ErrExecutionBackendLost = errors.New("execution backend lost")

// ErrContainerOwnershipLost means the companion closed an established ownership
// lease. It is a more specific diagnostic for Pod backends.
var ErrContainerOwnershipLost = errors.New("executor container ownership connection lost")

const (
	PlacementDirect  = "direct"
	PlacementSystemd = "systemd"
)

type Owner string

const (
	OwnerCompanion Owner = "companion"
	OwnerSystemd   Owner = "systemd"
)

// Shell identifies the command interpreter advertised to executor clients.
type Shell struct {
	Name string
	Path string
}

func (s Shell) validate() error {
	if !filepath.IsAbs(s.Path) || (s.Name != "bash" && s.Name != "sh" && s.Name != "zsh") {
		return errors.New("executor shell requires a supported name and absolute path")
	}
	return nil
}

// ValidateExecutable verifies a configured shell from the executor's filesystem and identity.
func (s Shell) ValidateExecutable() error {
	if err := s.validate(); err != nil {
		return err
	}
	info, err := os.Stat(s.Path)
	if err != nil {
		return fmt.Errorf("executor shell: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("executor shell %q is not a regular file", s.Path)
	}
	if err := unix.Faccessat(unix.AT_FDCWD, s.Path, unix.X_OK, unix.AT_EACCESS); err != nil {
		return fmt.Errorf("executor shell %q is not executable: %w", s.Path, err)
	}
	return nil
}

// Transport bounds Runtime forwarding on the held OpenSession streams.
type Transport struct {
	NativeSendTimeout time.Duration
}

// Config describes the executor's process owner separately from command placement.
type Config struct {
	Transport                        Transport
	CommandTimeouts                  supervision.CommandTimeouts
	MaxOpenConnections               int
	MaxOutstandingCallsPerConnection int

	Shell            *Shell
	Owner            Owner
	URL              string
	Placement        string
	WorkloadLauncher *supervision.SystemdLauncher
	Limits           *envconfig.ExecutionLimits
	ContainerSocket  string
	Launcher         *supervision.SystemdLauncher
	Readiness        Readiness
	Health           HealthPolicy
	Shutdown         ShutdownPolicy
}

func (c Config) Validate(harnessLauncher *supervision.SystemdLauncher) error {
	if c.Shell != nil {
		if err := c.Shell.validate(); err != nil {
			return err
		}
	}
	if c.Placement != PlacementDirect && c.Placement != PlacementSystemd {
		return errors.New("unknown command placement")
	}
	if c.Placement == PlacementSystemd {
		if c.Owner != OwnerSystemd || c.WorkloadLauncher == nil {
			return errors.New("systemd command placement requires a systemd owner and workload limits")
		}
	} else if c.WorkloadLauncher != nil {
		return errors.New("workload launcher requires systemd command placement")
	}
	if err := ValidateURL(c.URL); err != nil {
		return err
	}
	if _, err := c.Readiness.Resolve(); err != nil {
		return err
	}
	if err := c.Shutdown.Resolve().Validate(); err != nil {
		return err
	}
	switch c.Owner {
	case OwnerCompanion:
		if !filepath.IsAbs(c.ContainerSocket) || c.Launcher != nil || harnessLauncher != nil {
			return errors.New("companion executor requires an absolute ownership socket and separate process supervision")
		}
		return nil
	case OwnerSystemd:
		if c.ContainerSocket != "" {
			return errors.New("systemd executor cannot use a companion socket")
		}
	default:
		return errors.New("executor requires an explicit owner")
	}
	if harnessLauncher == nil || c.Launcher == nil {
		return errors.New("supervised executor requires distinct workload and executor launchers with explicit leaf limits")
	}
	if harnessLauncher.Slice != supervision.WorkloadSlice || c.Launcher.Slice != supervision.ExecutorSlice {
		return errors.New("executor and harness launchers require their distinct systemd slices")
	}
	for _, launcher := range []*supervision.SystemdLauncher{harnessLauncher, c.Launcher} {
		if err := launcher.AggregateLimits.Validate(); err != nil {
			return err
		}
		if err := launcher.ValidateProcessLimits(launcher.ProcessLimits); err != nil {
			return err
		}
	}
	return nil
}

// Command builds the supervised execution service command.
func Command(binary, endpoint string, limits *envconfig.ExecutionLimits, shell *Shell) ([]string, error) {
	if shell == nil {
		return nil, errors.New("executor shell is required")
	}
	if err := shell.validate(); err != nil {
		return nil, err
	}
	command := []string{binary, "serve", "--listen", endpoint, "--shell-name", shell.Name, "--shell-path", shell.Path}
	if limits == nil {
		return nil, errors.New("execution limits are required")
	}
	raw, err := proto.Marshal(limits)
	if err != nil {
		return nil, fmt.Errorf("marshal execution limits: %w", err)
	}
	return append(command, "--limits-proto", base64.RawURLEncoding.EncodeToString(raw)), nil
}

type StartConfig struct {
	Config            Config
	Binary            string
	StateDir          string
	Environment       map[string]string
	Supervisor        *supervision.Supervisor
	CommandSupervisor *supervision.Supervisor
	// LaunchProcess binds an embedded execution backend to Runtime's process
	// controller.
	LaunchProcess func(context.Context, supervision.ProcessConfig) (*supervision.ManagedProcess, error)
}

type nativeProcess interface {
	PID() int
	Stdout() io.Reader
	Stderr() io.Reader
	Wait(context.Context) (int, error)
	Stop(context.Context) error
	ExitDescription() string
}

// StartOwned creates the platform-specific launch adapter used by the execution backend lifecycle.
func StartOwned(config StartConfig) Start {
	return func(ctx context.Context) (*supervision.Instance, error) {
		env := maps.Clone(config.Environment)
		if env == nil {
			env = make(map[string]string)
		}
		for _, name := range []string{"OPENAI_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_BASE_URL", "CODEX_HOME"} {
			delete(env, name)
		}
		shutdown := config.Config.Shutdown.Resolve()
		switch config.Config.Owner {
		case OwnerCompanion:
			return claimContainer(ctx, config.Config.ContainerSocket, env, config.Config.Limits, config.Config.Shell, shutdown.Companion())
		case OwnerSystemd:
		default:
			return nil, errors.New("execution backend requires an explicit owner")
		}
		if config.Supervisor == nil && config.LaunchProcess == nil {
			return nil, errors.New("execution backend supervisor is not configured")
		}
		command, err := Command(config.Binary, config.Config.URL, config.Config.Limits, config.Config.Shell)
		if err != nil {
			return nil, err
		}
		var commandListener *net.UnixListener
		if config.Config.Placement == PlacementSystemd {
			if err := config.Config.CommandTimeouts.Validate(); err != nil {
				return nil, err
			}
			if config.CommandSupervisor == nil {
				return nil, errors.New("systemd placement requires command supervisor")
			}
			if err := config.CommandSupervisor.WaitCommandScope(ctx); err != nil {
				return nil, fmt.Errorf("command scope readiness: %w", err)
			}
			commandListener, err = supervision.ListenCommandSocket("/run/agentplane-environment-runtime-lifetime/execution-commands.sock")
			if err != nil {
				return nil, err
			}
			command = append(command, "--command-socket", commandListener.Addr().String())
			command = append(command, config.Config.CommandTimeouts.Args()...)
		}
		launched := false
		defer func() {
			if !launched && commandListener != nil {
				_ = commandListener.Close()
			}
		}()
		processConfig := supervision.ProcessConfig{
			Command:      command,
			Dir:          config.StateDir,
			Env:          env,
			StopGrace:    shutdown.StopGrace,
			FenceTimeout: shutdown.FenceTimeout,
		}
		var process nativeProcess
		if config.LaunchProcess != nil {
			managed, err := config.LaunchProcess(ctx, processConfig)
			if err != nil {
				return nil, err
			}
			process = managed
		} else {
			native, err := config.Supervisor.NewProcess(processConfig)
			if err != nil {
				return nil, err
			}
			if err := native.Start(ctx); err != nil {
				return nil, err
			}
			process = native
		}
		done := make(chan error, 1)
		var stopCommands context.CancelFunc
		var commandsDone chan struct{}
		var commandsErr error
		if commandListener != nil {
			var bridgeCtx context.Context
			bridgeCtx, stopCommands = context.WithCancel(context.Background())
			commandsDone = make(chan struct{})
			go func() {
				commandsErr = config.Config.CommandTimeouts.ServeCommands(bridgeCtx, commandListener, config.CommandSupervisor, config.Binary, process.PID)
				close(commandsDone)
				if bridgeCtx.Err() == nil {
					select {
					case done <- errors.Join(ErrExecutionBackendLost, errors.New("command supervision stopped"), commandsErr):
					default:
					}
				}
			}()
		}

		launched = true
		go func() { _, _ = io.Copy(io.Discard, process.Stdout()) }()
		go func() { _, _ = io.Copy(os.Stderr, process.Stderr()) }()
		go func() {
			code, err := process.Wait(context.Background())
			select {
			case done <- errors.Join(ErrExecutionBackendLost, fmt.Errorf("execution backend exited: code=%d; %s", code, process.ExitDescription()), err):
			default:
			}
		}()
		stop := func(ctx context.Context) error {
			err := process.Stop(ctx)
			if stopCommands != nil {
				stopCommands()
				_ = commandListener.Close()
				select {
				case <-commandsDone:
					err = errors.Join(err, commandsErr)
				case <-ctx.Done():
					err = errors.Join(err, ctx.Err())
				}
			}
			return err
		}
		return &supervision.Instance{PID: process.PID(), Done: done, Stop: stop}, nil
	}
}

// Monitor bounds backend liveness for the embedded service lifetime; label names the probed surface in the loss error.
func Monitor(ctx context.Context, policy HealthPolicy, label string, check Probe) error {
	ticker := time.NewTicker(healthInterval)
	defer ticker.Stop()
	var failureSince time.Time
	for {
		select {
		case <-ctx.Done():
			return nil
		case tick := <-ticker.C:
			attempt, cancel := context.WithTimeout(ctx, policy.ProbeTimeout)
			err := check(attempt)
			cancel()
			if ctx.Err() != nil {
				return nil
			}
			if err == nil {
				failureSince = time.Time{}
				continue
			}
			if failureSince.IsZero() {
				failureSince = tick
			}
			if tick.Sub(failureSince) >= policy.FailureWindow {
				return errors.Join(ErrExecutionBackendLost, fmt.Errorf("%s: %w", label, err))
			}
		}
	}
}

func ValidateURL(value string) error {
	return validateURL(value, false)
}

// ValidateCompanionURL is ValidateURL that also accepts port 0, which asks the companion to choose a port
// and report it.
func ValidateCompanionURL(value string) error {
	return validateURL(value, true)
}

func validateURL(value string, allowEphemeral bool) error {
	u, err := url.Parse(value)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(u.Port())
	minimum := 1
	if allowEphemeral {
		minimum = 0
	}
	if err != nil || port < minimum || port > 65535 || u.Scheme != "ws" || u.Hostname() != "127.0.0.1" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		if allowEphemeral {
			return errors.New("executor URL must be ws://127.0.0.1:<port>, with port 0 choosing one")
		}
		return errors.New("executor URL must be ws://127.0.0.1:<nonzero port>")
	}
	return nil
}

// InheritedListener is the listen address a backend receives for a listener its supervisor opened: the first
// descriptor after standard input, output and error.
const InheritedListener = "fd:3"

// OpenListener opens the TCP listener a backend serves on: an inherited descriptor ("fd:N"), or the loopback
// address of a ws:// URL.
func OpenListener(listen string) (net.Listener, error) {
	if strings.HasPrefix(listen, "fd:") {
		return listener.Open(listen)
	}
	if err := ValidateURL(listen); err != nil {
		return nil, err
	}
	endpoint, _ := url.Parse(listen)
	return listener.Open(endpoint.Host)
}

type Refusal struct{ Reason string }

func (r Refusal) Error() string {
	return "executor companion refused to start the backend: " + r.Reason
}

// FenceContainer waits for an idle generation at startup, or proof that the
// specified previous owner's generation was fenced during shutdown.
func FenceContainer(ctx context.Context, socket, previous string) error {
	return retry.Do(ctx, retry.NewConstant(200*time.Millisecond), func(ctx context.Context) error {
		attempt, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		connection, err := executorcontrol.Dial(socket)
		if err != nil {
			return retry.RetryableError(err)
		}
		defer connection.Close()
		client := controlpb.NewCompanionControlServiceClient(connection)
		current, err := client.Inspect(attempt, &controlpb.InspectRequest{})
		if err != nil {
			return retry.RetryableError(err)
		}
		if current.GetGeneration() == "" {
			return retry.RetryableError(errors.New("executor companion returned no generation"))
		}
		if previous != "" && current.GetGeneration() != previous {
			// Generation changes only after a proven fence (or whole-container replacement).
			// A successor may already have claimed the new generation.
			return nil
		}
		if !current.GetOwned() && current.GetGeneration() != previous {
			return nil
		}
		if current.GetOwned() {
			if _, err := client.Fence(attempt, &controlpb.FenceRequest{Generation: current.GetGeneration()}); err != nil {
				return retry.RetryableError(err)
			}
		}
		return retry.RetryableError(errors.New("waiting for executor process-domain fence"))
	})
}

func claimContainer(ctx context.Context, socket string, env map[string]string, limits *envconfig.ExecutionLimits, shell *Shell, shutdown ShutdownPolicy) (*supervision.Instance, error) {
	connection, err := executorcontrol.Dial(socket)
	if err != nil {
		return nil, err
	}
	// The handshake is bounded by ctx; the established stream lives until Stop.
	leaseCtx, cancelLease := context.WithCancel(context.Background())
	stopHandshake := context.AfterFunc(ctx, cancelLease)
	request := &controlpb.ClaimRequest{Environment: env, Limits: limits, Shutdown: shutdown.Proto()}
	if shell != nil {
		request.ShellName, request.ShellPath = shell.Name, shell.Path
	}
	stream, err := controlpb.NewCompanionControlServiceClient(connection).Claim(leaseCtx, request)
	var claim *controlpb.ClaimResponse
	if err == nil {
		claim, err = stream.Recv()
	}
	stopHandshake()
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		cancelLease()
		_ = connection.Close()
		if status.Code(err) == codes.FailedPrecondition {
			return nil, Refusal{Reason: status.Convert(err).Message()}
		}
		return nil, err
	}
	if claim.GetGeneration() == "" {
		cancelLease()
		_ = connection.Close()
		return nil, errors.New("executor companion returned no generation")
	}
	done := make(chan error, 1)
	go func() {
		_, err := stream.Recv()
		done <- errors.Join(ErrExecutionBackendLost, ErrContainerOwnershipLost, err)
	}()
	return &supervision.Instance{Done: done, Stop: func(ctx context.Context) error {
		cancelLease()
		_ = connection.Close()
		return FenceContainer(ctx, socket, claim.GetGeneration())
	}}, nil
}
