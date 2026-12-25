// healthprobe checks a service through its verified TLS RPC listener.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	transport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	health "google.golang.org/grpc/health/grpc_health_v1"
)

func run() error {
	target := flag.String("target", "", "RPC host:port")
	caFile := flag.String("ca-file", "", "absolute path to trust roots")
	serverURI := flag.String("server-uri", "", "expected server SPIFFE URI")
	service := flag.String("service", "", "health service name")
	secondTarget := flag.String("second-target", "", "additional RPC host:port required for readiness")
	secondURI := flag.String("second-server-uri", "", "expected additional server SPIFFE URI")
	flag.Parse()
	if *target == "" {
		return fmt.Errorf("target is required")
	}
	if (*secondTarget == "") != (*secondURI == "") {
		return fmt.Errorf("second-target and second-server-uri must be supplied together")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := check(ctx, *target, *caFile, *serverURI, *service); err != nil {
		return fmt.Errorf("%s: %w", *target, err)
	}
	if *secondTarget != "" {
		if err := check(ctx, *secondTarget, *caFile, *secondURI, ""); err != nil {
			return fmt.Errorf("%s: %w", *secondTarget, err)
		}
	}
	return nil
}

func check(ctx context.Context, target, caFile, serverURI, service string) error {
	tls := &transport.ClientTLS{CAFile: caFile, ServerURI: serverURI}
	credentials, err := tls.Credentials()
	if err != nil {
		return err
	}
	connection, err := grpc.NewClient(target, grpc.WithTransportCredentials(credentials), grpc.WithDisableRetry())
	if err != nil {
		return err
	}
	defer connection.Close()
	response, err := health.NewHealthClient(connection).Check(ctx, &health.HealthCheckRequest{Service: service})
	if err != nil {
		return err
	}
	if response.Status != health.HealthCheckResponse_SERVING {
		return fmt.Errorf("service health: %s", response.Status)
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
