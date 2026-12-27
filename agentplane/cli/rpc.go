package cli

import (
	"encoding/json"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	_ "github.com/agentydragon/ducktape/agentplane/proto/actionpb" // Register Action options for descriptor JSON.
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

func (a *app) rpcCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "rpc SERVICE [METHOD [JSON|@FILE|-]]",
		Short: "Discover and call unary RPCs",
		Long: `Choose actions, egress, environments, history, sessions or threads.
SERVICE prints a ServiceDescriptorProto in ProtoJSON. Add METHOD for its method
(MethodDescriptorProto), input and output (DescriptorProto) schemas.
See google/protobuf/descriptor.proto. Supply a ProtoJSON request ({} for empty)
to invoke a unary method and print its full response.`,
		Args: cobra.RangeArgs(1, 3),
		RunE: func(_ *cobra.Command, args []string) error {
			return a.runRPC(args)
		},
	}
}

func (a *app) runRPC(args []string) error {
	group := strings.ToUpper(args[0])
	var name protoreflect.FullName
	switch args[0] {
	case "actions":
		name = "agentplane.action_service.ActionService"
	case "history":
		name = "agentplane.history_service.HistoryService"
	case "environments":
		name = "agentplane.environments.v1.EnvironmentService"
	case "egress":
		group = "EGRESS_GRPC"
		name = "agentplane.egress.EgressRulesService"
	case "sessions":
		name = "agentplane.runner_gateway.dispatcher.SessionDispatcherService"
	case "threads":
		name = "agentplane.thread_service.api.threads.ThreadService"
	default:
		return invocation.UsageFailure("expected actions, egress, environments, history, sessions or threads")
	}
	cc, err := a.ConnectGRPC(group)
	if err != nil {
		return err
	}
	defer cc.Close()
	ctx, cancel := a.Deadline()
	defer cancel()
	svc, err := discovery.Service(ctx, cc, name)
	if err != nil {
		return invocation.GRPCFailure(ctx, err)
	}
	methods := svc.Methods()
	if len(args) == 1 {
		return a.showRPCProto(protodesc.ToServiceDescriptorProto(svc))
	}
	m := methods.ByName(protoreflect.Name(args[1]))
	if m == nil {
		return invocation.UsageFailure("unknown method %s on %s", args[1], name)
	}
	if len(args) == 2 {
		descriptors := make(map[string]json.RawMessage)
		for key, message := range map[string]proto.Message{
			"method": protodesc.ToMethodDescriptorProto(m),
			"input":  protodesc.ToDescriptorProto(m.Input()),
			"output": protodesc.ToDescriptorProto(m.Output()),
		} {
			raw, err := invocation.ProtoJSON(message)
			if err != nil {
				return err
			}
			descriptors[key] = raw
		}
		return a.ShowJSON(descriptors)
	}
	if m.IsStreamingClient() || m.IsStreamingServer() {
		return invocation.UsageFailure("cannot invoke streaming method %s", m.Name())
	}
	raw, err := a.ReadValue("request", args[2])
	if err != nil {
		return err
	}
	in, out := dynamicpb.NewMessage(m.Input()), dynamicpb.NewMessage(m.Output())
	if err := protojson.Unmarshal(raw, in); err != nil {
		return invocation.UsageFailure("invalid %s: %v", m.Input().FullName(), err)
	}
	if err := cc.Invoke(ctx, "/"+string(name)+"/"+string(m.Name()), in, out); err != nil {
		return invocation.GRPCFailure(ctx, err)
	}
	return a.showRPCProto(out)
}

func (a *app) showRPCProto(message proto.Message) error {
	raw, err := invocation.ProtoJSON(message)
	if err != nil {
		return err
	}
	return a.ShowJSON(json.RawMessage(raw))
}
