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
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"
)

type Hosts struct {
	catalog *rpctool.Catalog
	stop    context.CancelFunc
	conns   []*grpc.ClientConn
}

func Open(ctx context.Context, settings []*peertlsconfig.ToolPeer, pin func(string) (credentials.TransportCredentials, error)) (*Hosts, error) {
	ctx, cancel := context.WithCancel(ctx)
	h := &Hosts{stop: cancel}
	var peers []rpctool.Peer
	for _, target := range settings {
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
		peers = append(peers, rpctool.Peer{Group: target.GetGroup(), Service: protoreflect.FullName(target.GetService()), CallerProfile: target.GetCallerProfileId(), Conn: conn})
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
	Action *pb.Action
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
		action := &pb.Action{Group: tool.Group, Name: tool.Name, Description: tool.Description, RpcMethod: tool.Path, InputSchema: input, AllowedProfileIds: []string{tool.CallerProfile}, DirectToolProfileId: &tool.CallerProfile}
		bindings = append(bindings, &Binding{Tool: tool, Action: action})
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
		if action.GetName() == b.Name && (action.GetRpcMethod() != b.Path || !slices.Contains(action.GetAllowedProfileIds(), b.CallerProfile)) {
			return fmt.Errorf("conflicting tool bindings for %s/%s", b.Group, b.Name)
		}
	}
	return nil
}
