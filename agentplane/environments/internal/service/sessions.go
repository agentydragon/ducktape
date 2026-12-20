package service

import (
	"context"
	"database/sql"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Sessions is the embedded dispatcher's fixed capability. Never inherit an
// incoming RPC's principal or delegation when reading the delivery inventory.
type Sessions struct {
	s       *Service
	methods auth.Methods
	timeout time.Duration
}

func NewSessions(s *Service, methods auth.Methods, timeout time.Duration) Sessions {
	return Sessions{s, methods, timeout}
}

func (c Sessions) reader(method string) (environmentCaller, error) {
	if !c.methods.AllowsService(method, peertls.SessionsURI) || !c.s.serviceReaders.Has(peertls.SessionsURI) {
		return environmentCaller{}, status.Error(codes.PermissionDenied, "Sessions is not an inventory reader")
	}
	return environmentCaller{localSessions: true, service: &auth.ServicePrincipal{SPIFFEID: peertls.SessionsURI}}, nil
}

func (c Sessions) GetEnvironment(ctx context.Context, r *environmentpb.GetEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.EnvironmentDescriptor, error) {
	caller, err := c.reader(environmentpb.EnvironmentService_GetEnvironment_FullMethodName)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	result, _, err := c.s.getEnvironment(ctx, r, caller)
	return result, err
}

func (c Sessions) ListEnvironments(ctx context.Context, r *environmentpb.ListEnvironmentsRequest, _ ...grpc.CallOption) (*environmentpb.ListEnvironmentsResponse, error) {
	caller, err := c.reader(environmentpb.EnvironmentService_ListEnvironments_FullMethodName)
	if err != nil {
		return nil, err
	}
	if r.GetLimit() < 1 || r.GetLimit() > maxLimit {
		return nil, status.Errorf(codes.InvalidArgument, "limit must be between 1 and %d", maxLimit)
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return c.s.listAll(ctx, r, caller)
}

func (c Sessions) Follow(ctx context.Context, send func(*environmentpb.WatchEnvironmentsResponse) error) error {
	const method = environmentpb.EnvironmentService_WatchEnvironments_FullMethodName
	caller, err := c.reader(method)
	if err != nil {
		return err
	}
	check := func(context.Context) error { _, err := c.reader(method); return err }
	return c.s.watchInventory(ctx, caller, check, func(frame *environmentpb.WatchEnvironmentsResponse) error {
		if err := check(ctx); err != nil {
			return err
		}
		return send(frame)
	})
}

// WakeWithDebit binds the debit to this request's guarded generation write.
// Authorization and all cluster reads still precede the transaction.
func (c Sessions) WakeWithDebit(ctx context.Context, r *environmentpb.WakeEnvironmentRequest, debit func(context.Context, *sql.Tx) error) (*environmentpb.WakeEnvironmentResponse, error) {
	service := *c.s
	records := service.writes
	records.WakeDebit = debit
	service.lifecycle = service.lifecycle.WithWakeRecords(records)
	c.s = &service
	return c.WakeEnvironment(ctx, r)
}

func (c Sessions) WakeEnvironment(ctx context.Context, r *environmentpb.WakeEnvironmentRequest, _ ...grpc.CallOption) (*environmentpb.WakeEnvironmentResponse, error) {
	if !c.methods.AllowsService(environmentpb.EnvironmentService_WakeEnvironment_FullMethodName, peertls.SessionsURI) {
		return nil, status.Error(codes.PermissionDenied, "Sessions is not a wake executor")
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	return c.s.wake(ctx, r, peertls.SessionsURI)
}
