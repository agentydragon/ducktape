// dispatcherreflection serves the Dispatcher tool descriptors to the Sampler subprocess fixture.
package main

import (
	"context"
	"errors"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	fd, err := strconv.ParseUint(os.Getenv("FIXTURE_DISPATCHER_FD"), 10, 32)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), "dispatcher fixture listener")
	listener, err := net.FileListener(file)
	_ = file.Close()
	if err != nil {
		return err
	}
	defer listener.Close()
	tls := peertls.Config{
		CertFile: os.Getenv("FIXTURE_DISPATCHER_CERT"), KeyFile: os.Getenv("FIXTURE_DISPATCHER_KEY"),
		CAFile: os.Getenv("FIXTURE_DISPATCHER_CA"),
	}
	creds, err := tls.ServerCredentials(peertls.CentralSamplerURI)
	if err != nil {
		return err
	}
	server := grpc.NewServer(grpc.Creds(creds))
	if err := discovery.Register(server, &dispatcherpb.SessionDispatcherService_ServiceDesc); err != nil {
		return err
	}
	healthpb.RegisterHealthServer(server, health.NewServer())
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	done := context.AfterFunc(ctx, server.Stop)
	defer done()
	if err := server.Serve(listener); !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	return nil
}
