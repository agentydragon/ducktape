package companion

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/companion/control"
	controlpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/companion/control/controlpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// ErrNotPID1 reports that the companion cannot own its required PID namespace.
var ErrNotPID1 = errors.New("executor companion must run as PID 1 in a private container PID namespace")

// RequirePID1 rejects execution outside the private container PID namespace.
func RequirePID1() error {
	if os.Getpid() != 1 {
		return ErrNotPID1
	}
	return nil
}

type Config struct {
	Socket       string
	Listen       string
	Binary       string
	HealthListen string
}

// Run must own PID 1 in a private container PID namespace. Returning exits that
// namespace, letting the runtime kill even children that escaped their process
// group. This mode never runs as an ordinary VM child.
func Run(config Config) error {
	if err := RequirePID1(); err != nil {
		return err
	}
	supervisor, err := supervision.NewPID1Supervisor()
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	return serve(ctx, config, supervisor)
}

func healthHandler(socket string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		connection, err := control.Dial(socket)
		if err != nil {
			http.Error(w, "companion control unavailable", http.StatusServiceUnavailable)
			return
		}
		defer connection.Close()
		response, err := controlpb.NewCompanionControlServiceClient(connection).Inspect(ctx, &controlpb.InspectRequest{})
		if err != nil || response.GetGeneration() == "" {
			http.Error(w, "companion control unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func serve(ctx context.Context, config Config, supervisor *supervision.Supervisor) error {
	socket := config.Socket
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return err
	}
	// Bind under a staging name and rename into place: listen(2) creates the socket with the umask's
	// mode, so binding the final path directly would expose it until the chmod. The staging name has
	// the socket's length because sun_path is capped, so a longer name could fail to bind where the
	// socket itself fits.
	staging := socket[:len(socket)-1] + "~"
	if staging == socket {
		staging = socket[:len(socket)-1] + "#"
	}
	for _, path := range []string{socket, staging} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: staging, Net: "unix"})
	if err != nil {
		return err
	}
	// Close would unlink the staging name; the renamed socket is removed below instead.
	listener.SetUnlinkOnClose(false)
	defer listener.Close()
	if err := os.Chmod(staging, 0o600); err != nil {
		return errors.Join(err, os.Remove(staging))
	}
	if err := os.Rename(staging, socket); err != nil {
		return errors.Join(err, os.Remove(staging))
	}
	defer os.Remove(socket)
	healthListener, err := net.Listen("tcp", config.HealthListen)
	if err != nil {
		return err
	}
	defer healthListener.Close()
	executor, err := openExecutorEndpoint(config.Listen)
	if err != nil {
		return err
	}
	defer executor.close()
	lifetime, cancel := context.WithCancel(ctx)
	defer cancel()
	state := &companionOwnership{
		status:        companionStatus{Generation: uuid.NewString()},
		fenceRequests: make(chan struct{}, 1),
	}
	go state.fenceLoop(lifetime, cancel, supervisor)
	controlServer := grpc.NewServer(append([]grpc.ServerOption{grpc.MaxRecvMsgSize(1 << 20)}, requestvalidation.ServerOptions()...)...)
	controlpb.RegisterCompanionControlServiceServer(controlServer, &companionControl{
		lifetime: lifetime, cancel: cancel, state: state, config: config, supervisor: supervisor,
		executor: executor, healthAddress: healthListener.Addr().String(),
	})
	healthServerGRPC := health.NewServer()
	healthServerGRPC.SetServingStatus(controlpb.CompanionControlService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(controlServer, healthServerGRPC)
	healthServer := &http.Server{
		Handler:           healthHandler(socket),
		ReadHeaderTimeout: time.Second,
		WriteTimeout:      2 * time.Second,
		IdleTimeout:       5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return lifetime },
	}
	stop := context.AfterFunc(lifetime, func() {
		controlServer.Stop()
		_ = healthServer.Close()
	})
	defer stop()
	var servers errgroup.Group
	servers.Go(func() error {
		defer cancel()
		err := healthServer.Serve(healthListener)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
	servers.Go(func() error {
		defer cancel()
		return controlServer.Serve(listener)
	})
	return servers.Wait()
}

type companionStatus struct {
	Generation string
	Owned      bool
}

type companionControl struct {
	controlpb.UnimplementedCompanionControlServiceServer
	lifetime   context.Context
	cancel     context.CancelFunc
	state      *companionOwnership
	config     Config
	supervisor *supervision.Supervisor
	executor   executorEndpoint
	// healthAddress is where the HTTP health endpoint listens, with its port resolved.
	healthAddress string
}

// executorEndpoint is the address the executor serves on. A fixed URL is bound by the backend itself. A URL
// with port 0 is opened here and kept open for the companion's life, so no other process can take its port,
// and each native backend inherits it.
type executorEndpoint struct {
	url      string
	listener *net.TCPListener
}

func openExecutorEndpoint(listen string) (executorEndpoint, error) {
	endpoint, err := url.Parse(listen)
	if err != nil {
		return executorEndpoint{}, err
	}
	if endpoint.Port() != "0" {
		return executorEndpoint{url: listen}, nil
	}
	opened, err := listener.Open(endpoint.Host)
	if err != nil {
		return executorEndpoint{}, err
	}
	tcp, ok := opened.(*net.TCPListener)
	if !ok {
		opened.Close()
		return executorEndpoint{}, errors.New("executor listener is not a TCP listener")
	}
	return executorEndpoint{url: "ws://" + tcp.Addr().String(), listener: tcp}, nil
}

func (e executorEndpoint) close() {
	if e.listener != nil {
		_ = e.listener.Close()
	}
}

func (s *companionControl) Inspect(_ context.Context, _ *controlpb.InspectRequest) (*controlpb.InspectResponse, error) {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	return &controlpb.InspectResponse{
		Generation: s.state.status.Generation, Owned: s.state.status.Owned,
		ListenUrl: s.executor.url, HealthAddress: s.healthAddress,
	}, nil
}

func (s *companionControl) Fence(_ context.Context, request *controlpb.FenceRequest) (*controlpb.FenceResponse, error) {
	if request.GetGeneration() == "" {
		return nil, status.Error(codes.InvalidArgument, "fence requires a generation")
	}
	s.state.requestFence(request.GetGeneration())
	return &controlpb.FenceResponse{}, nil
}

func (s *companionControl) Claim(request *controlpb.ClaimRequest, stream grpc.ServerStreamingServer[controlpb.ClaimResponse]) error {
	command, files, err := s.command(request)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	// The backend has its own copies once it starts; ours must not outlive this claim.
	defer func() {
		for _, file := range files {
			_ = file.Close()
		}
	}()
	s.state.mu.Lock()
	if s.state.status.Owned || s.state.fencing {
		s.state.mu.Unlock()
		s.cancel()
		return status.Error(codes.Aborted, "executor companion already owned or fencing")
	}
	shutdown := backend.ShutdownPolicyFromProto(request.GetShutdown())
	if request.GetShutdown() == nil {
		// CLEANUP(added 2026-12-31): Require the claim policy when Runtime requires executor.shutdown.
		shutdown = (backend.ShutdownPolicy{}).Resolve().Companion()
	}
	if shutdown.StopGrace <= 0 || shutdown.StopGrace >= shutdown.FenceTimeout {
		s.state.mu.Unlock()
		return status.Error(codes.InvalidArgument, "executor stop grace must be positive and shorter than its fence timeout")
	}
	process, err := s.supervisor.NewProcess(supervision.ProcessConfig{
		Command:    command,
		Env:        request.GetEnvironment(),
		StopGrace:  shutdown.StopGrace,
		ExtraFiles: files,
	})
	if err != nil {
		s.state.mu.Unlock()
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	if err := process.Start(s.lifetime); err != nil {
		// No process started, so this idle generation does not need a fence.
		fmt.Fprintln(os.Stderr, "start execution backend:", err)
		s.state.mu.Unlock()
		return status.Error(codes.FailedPrecondition, err.Error()+"; "+process.ExitDescription())
	}
	expectedExit := &atomic.Bool{}
	leaseDone := make(chan struct{})
	s.state.status.Owned = true
	s.state.process = process
	s.state.fenceTimeout = shutdown.FenceTimeout
	s.state.lease = leaseDone
	s.state.expectedExit = expectedExit
	generation := s.state.status.Generation
	s.state.mu.Unlock()
	// Cancellation, transport loss, or an incomplete handshake must fence this owner.
	defer s.state.requestFence(generation)
	go forwardOutput(s.lifetime, s.cancel, "stdout", process.Stdout(), os.Stdout)
	go forwardOutput(s.lifetime, s.cancel, "stderr", process.Stderr(), os.Stderr)
	if err := process.CloseStdin(); err != nil {
		fmt.Fprintln(os.Stderr, "close execution backend stdin:", err)
		s.cancel()
		return status.Error(codes.Unavailable, "could not close executor stdin")
	}
	go waitForExecutor(process, expectedExit, func() { s.state.unexpectedExit(process) })
	if err := streaming.SendWithin(stream.Context(), 3*time.Second, stream.Send, &controlpb.ClaimResponse{Generation: generation}); err != nil {
		// As with a failed claim response before gRPC, an unconfirmed owner exits the container.
		s.cancel()
		return status.Error(codes.Unavailable, "could not send executor ownership")
	}
	select {
	case <-stream.Context().Done():
		return stream.Context().Err()
	case <-leaseDone:
		return nil
	case <-s.lifetime.Done():
		return status.Error(codes.Unavailable, "executor companion is stopping")
	}
}

// command is the backend's command line and the listener descriptor it inherits for an ephemeral port.
func (s *companionControl) command(request *controlpb.ClaimRequest) ([]string, []*os.File, error) {
	endpoint := s.executor.url
	var files []*os.File
	if s.executor.listener != nil {
		file, err := s.executor.listener.File()
		if err != nil {
			return nil, nil, fmt.Errorf("duplicate the executor listener: %w", err)
		}
		files, endpoint = []*os.File{file}, backend.InheritedListener
	}
	shell := backend.Shell{Name: request.GetShellName(), Path: request.GetShellPath()}
	command, err := backend.Command(s.config.Binary, endpoint, request.GetLimits(), &shell)
	if err != nil {
		for _, file := range files {
			_ = file.Close()
		}
		return nil, nil, err
	}
	return command, files, nil
}

type companionOwnership struct {
	mu            sync.Mutex
	status        companionStatus
	process       *supervision.Process
	fenceTimeout  time.Duration
	lease         chan struct{}
	expectedExit  *atomic.Bool
	fencing       bool
	pendingFence  string
	fenceRequests chan struct{}
}

func (s *companionOwnership) requestFence(generation string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation == "" || s.status.Generation != generation || !s.status.Owned || s.fencing || s.pendingFence == generation {
		return
	}
	s.pendingFence = generation
	select {
	case s.fenceRequests <- struct{}{}:
	default:
		// A previous wake-up will consume pendingFence. Keep the newest generation.
	}
}

func (s *companionOwnership) unexpectedExit(process *supervision.Process) {
	s.mu.Lock()
	unexpected := s.process == process && s.expectedExit != nil && !s.expectedExit.Load()
	generation := s.status.Generation
	s.mu.Unlock()
	if unexpected {
		s.requestFence(generation)
	}
}

func (s *companionOwnership) fenceLoop(
	lifetime context.Context,
	cancel context.CancelFunc,
	supervisor *supervision.Supervisor,
) {
	for {
		select {
		case <-lifetime.Done():
			return
		case <-s.fenceRequests:
			s.mu.Lock()
			generation := s.pendingFence
			s.pendingFence = ""
			if generation == "" || s.status.Generation != generation || !s.status.Owned || s.fencing {
				s.mu.Unlock()
				continue
			}
			process := s.process
			if process == nil || s.expectedExit == nil {
				s.mu.Unlock()
				fmt.Fprintln(os.Stderr, "owned execution backend has no process lifecycle handle")
				cancel()
				return
			}
			s.fencing = true
			s.expectedExit.Store(true)
			lease := s.lease
			fenceTimeout := s.fenceTimeout
			s.mu.Unlock()

			fenceCtx, finish := context.WithTimeout(lifetime, fenceTimeout)
			err := process.Stop(fenceCtx)
			if err == nil {
				err = supervisor.FenceNamespace(fenceCtx)
			}
			finish()
			if err != nil {
				fmt.Fprintln(os.Stderr, "fence execution backend process domain:", err)
				// An incomplete in-container fence falls back to the runtime's
				// whole-namespace teardown.
				cancel()
				return
			}

			s.mu.Lock()
			if s.process != process {
				s.mu.Unlock()
				fmt.Fprintln(os.Stderr, "execution backend changed during process-domain fence")
				cancel()
				return
			}
			s.status.Generation = uuid.NewString()
			s.status.Owned = false
			s.process = nil
			s.fenceTimeout = 0
			s.lease = nil
			s.expectedExit = nil
			s.fencing = false
			s.mu.Unlock()
			if lease != nil {
				close(lease)
			}
		}
	}
}

func waitForExecutor(process *supervision.Process, expectedExit *atomic.Bool, unexpectedExit func()) {
	code, err := process.Wait(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "execution backend cleanup failed:", err)
	} else {
		fmt.Fprintln(os.Stderr, "execution backend exited with status:", code)
	}
	if !expectedExit.Load() {
		unexpectedExit()
	}
}

// Process streams can outlive the direct child when an escaped descendant inherits them. PID 1
// must be able to return so the container runtime can fence those descendants.
func forwardOutput(ctx context.Context, cancel context.CancelFunc, name string, source io.Reader, destination io.Writer) {
	if _, err := io.Copy(destination, source); err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "copy execution backend %s: %v\n", name, err)
		cancel()
	}
}
