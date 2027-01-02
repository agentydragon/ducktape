// Package directtools joins reflected methods to the existing Action tool surface.
package directtools

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
)

type Hosts struct {
	catalog *rpctool.Catalog
	titles  map[string]string
	stop    context.CancelFunc
	conns   []*grpc.ClientConn
}

func Open(ctx context.Context, settings []*peertlsconfig.ToolPeer, pin func(string) (credentials.TransportCredentials, error)) (*Hosts, error) {
	ctx, cancel := context.WithCancel(ctx)
	h := &Hosts{stop: cancel, titles: make(map[string]string)}
	var peers []rpctool.Peer
	for _, target := range settings {
		h.titles[target.GetGroup()] = target.GetTitle()
		creds, err := pin(target.GetServerUri())
		if err != nil {
			h.Close()
			return nil, err
		}
		conn, err := grpc.NewClient(target.GetTarget(), grpctracing.ClientOptions(creds, grpc.WithDisableRetry())...)
		if err != nil {
			h.Close()
			return nil, err
		}
		h.conns = append(h.conns, conn)
		peers = append(peers, rpctool.Peer{
			Group: target.GetGroup(), Service: protoreflect.FullName(target.GetService()), Conn: conn,
			RefreshInterval: target.GetRefreshInterval().AsDuration(), RefreshTimeout: target.GetRefreshTimeout().AsDuration(),
			RequestTimeout: target.GetRequestTimeout().AsDuration(),
		})
	}
	catalog, err := rpctool.NewCatalog(peers)
	if err != nil {
		h.Close()
		return nil, err
	}
	h.catalog = catalog
	catalog.Start(ctx, func(group string, err error) {
		slog.WarnContext(ctx, "tool service unavailable", "group", group, "error", err)
	})
	return h, nil
}

// WaitForDiscovery waits for the first installed tool snapshot for a configured group.
func (h *Hosts) WaitForDiscovery(ctx context.Context, group string) error {
	return h.catalog.WaitForDiscovery(ctx, group)
}

func (h *Hosts) Close() {
	if h != nil {
		h.stop()
		for _, c := range h.conns {
			_ = c.Close()
		}
	}
}

type Binding struct {
	*rpctool.Tool
	// GroupTitle is the configured title of the binding's group.
	GroupTitle string
	Action     *pb.Action
}

func (h *Hosts) Bindings() []*Binding {
	if h == nil {
		return nil
	}
	var bindings []*Binding
	for _, tool := range h.catalog.Tools() {
		input := new(structpb.Struct)
		if err := input.UnmarshalJSON(tool.Schema); err != nil {
			continue
		}
		// A direct call runs under no execution profile: the receiver checks the caller's own access.
		action := &pb.Action{Group: tool.Group, Name: tool.Name, Description: tool.Description, RpcMethod: tool.Path, InputSchema: input}
		bindings = append(bindings, &Binding{Tool: tool, GroupTitle: h.titles[tool.Group], Action: action})
	}
	slices.SortFunc(bindings, func(a, b *Binding) int { return strings.Compare(a.Path, b.Path) })
	return bindings
}

// Check prevents a conflicting durable operation from shadowing a local tool.
func (b *Binding) Check(group *pb.ActionGroup) error {
	if group == nil {
		return nil
	}
	if group.GetExecutorKind() != pb.ExecutorKind_EXECUTOR_KIND_GRPC {
		return fmt.Errorf("conflicting executor for %s", b.Group)
	}
	for _, action := range group.GetActions() {
		if action.GetName() == b.Name && action.GetRpcMethod() != b.Path {
			return fmt.Errorf("conflicting tool bindings for %s/%s", b.Group, b.Name)
		}
	}
	return nil
}

// DescribeFailure is what the agent reads of a failed call: why its arguments were refused, or the receiver's code and
// message. A write the receiver did not answer may still have been applied.
func (b *Binding) DescribeFailure(err error) string {
	s, ok := status.FromError(err)
	if !ok || b.Read {
		return err.Error()
	}
	switch s.Code() {
	case codes.Unknown, codes.DeadlineExceeded, codes.Canceled, codes.Unavailable, codes.Internal, codes.DataLoss:
		return err.Error() + ". The write may have been applied: read its target before repeating it."
	}
	return err.Error()
}
