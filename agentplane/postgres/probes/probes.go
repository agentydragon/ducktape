// Package probes is the standard gRPC health service of an Agentplane service, for Kubernetes' native
// probes: liveness while the process answers, and readiness while the conditions the service owns hold.
package probes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

// LivenessService is the health Check service name of the liveness verdict; the empty name is readiness.
const LivenessService = "livez"

// queryBound bounds the readiness query, so a database that hangs fails the probe rather than holds it.
const queryBound = 5 * time.Second

// Dependency is one condition a service adds to readiness, named for the log line that reports its refusal.
type Dependency struct {
	Name string
	// Ready is the condition, read at the moment of the Check.
	Ready func() bool
	// Facts adds what the dependency says about itself to a refusal log; nil adds nothing.
	Facts func() []any
}

// ReadinessService names an additional independently ready endpoint on the same health service.
// It has its own verdict and dependencies; it does not change the empty service's readiness.
type ReadinessService struct {
	Name         string
	Ready        func(context.Context) bool
	Dependencies []Dependency
}

// Probes admits every caller, because the kubelet sends no bearer.
//
// The empty service is readiness: the base verdict of New or NewReadiness together with every Dependency.
// The livez service is liveness: SERVING while the process answers, so an outage is waited out instead of
// restarting the service. Watch is not served.
type Probes struct {
	healthpb.UnimplementedHealthServer
	db        *sql.DB
	hub       *wakeups.Hub
	readiness func(context.Context) bool
	deps      []Dependency
	services  map[string]ReadinessService
	draining  atomic.Bool
}

// New serves readiness from PostgreSQL: the LISTEN connection is up and a query succeeds, until Drain.
func New(db *sql.DB, hub *wakeups.Hub, dependencies ...Dependency) *Probes {
	return &Probes{db: db, hub: hub, deps: dependencies}
}

// NewReadiness serves readiness from a predicate the service owns, for a process that answers from
// something other than PostgreSQL: a policy index, its own decision writes, an Identity view.
func NewReadiness(ready func(context.Context) bool, dependencies ...Dependency) *Probes {
	return &Probes{readiness: ready, deps: dependencies}
}

// AddReadinessService adds an independently reported readiness service. Register it before the server starts.
// The named service observes Drain and the empty service's readiness is unaffected by it.
func (p *Probes) AddReadinessService(service ReadinessService) error {
	if service.Name == "" || service.Name == LivenessService {
		return errors.New("readiness service requires a non-reserved name")
	}
	if service.Ready == nil {
		return errors.New("readiness service requires a verdict")
	}
	if p.services == nil {
		p.services = make(map[string]ReadinessService)
	}
	if _, exists := p.services[service.Name]; exists {
		return fmt.Errorf("readiness service %q is already registered", service.Name)
	}
	p.services[service.Name] = service
	return nil
}

// Drain makes readiness NOT_SERVING from now on, so that the service gets no new callers while it stops.
func (p *Probes) Drain() { p.draining.Store(true) }

func (p *Probes) Check(ctx context.Context, request *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	var serving bool
	switch request.GetService() {
	case "":
		serving = p.checkReadiness(ctx, p.readiness, p.deps)
	case LivenessService:
		serving = true
	default:
		service, ok := p.services[request.GetService()]
		if !ok {
			return nil, status.Error(codes.NotFound, "unknown service")
		}
		serving = p.checkReadiness(ctx, service.Ready, service.Dependencies)
	}
	if serving {
		return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
	}
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_NOT_SERVING}, nil
}

func (p *Probes) checkReadiness(ctx context.Context, ready func(context.Context) bool, dependencies []Dependency) bool {
	if p.draining.Load() {
		return false
	}
	if ready != nil {
		if !ready(ctx) {
			return false
		}
	} else if !p.postgresReady(ctx) {
		return false
	}
	return p.dependenciesReady(ctx, dependencies)
}

func (p *Probes) postgresReady(ctx context.Context) bool {
	// The error text can carry the connection string; the type names the failure.
	if err := p.hub.Ping(); err != nil {
		slog.WarnContext(ctx, "PostgreSQL wakeups unavailable", "error_type", fmt.Sprintf("%T", err))
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, queryBound)
	defer cancel()
	if _, err := p.db.ExecContext(ctx, "SELECT 1"); err != nil {
		slog.WarnContext(ctx, "PostgreSQL unavailable", "error_type", fmt.Sprintf("%T", err))
		return false
	}
	return true
}

// dependenciesReady logs the first dependency that refuses, with what it says about itself, if any.
func (p *Probes) dependenciesReady(ctx context.Context, dependencies []Dependency) bool {
	for _, dependency := range dependencies {
		if dependency.Ready() {
			continue
		}
		slog.WarnContext(ctx, "readiness dependency unavailable", append([]any{"dependency", dependency.Name}, dependency.facts()...)...)
		return false
	}
	return true
}

func (d Dependency) facts() []any {
	if d.Facts == nil {
		return nil
	}
	return d.Facts()
}
