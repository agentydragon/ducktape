package cli

import (
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

func (a *app) rpcCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "rpc SERVICE [METHOD [JSON|@FILE|-]]",
		Short: "Discover and call unary RPCs",
		Long:  "Choose actions, egress, environments, history, sessions or threads to list unary RPCs, add a method for its request fields, or supply a ProtoJSON request ({} for empty) to invoke it. Calls print the full ProtoJSON response. Uses the configured service credentials.",
		Args:  cobra.RangeArgs(1, 3),
		RunE: func(_ *cobra.Command, args []string) error {
			return a.runRPC(args)
		},
	}
}

func methodHelp(m protoreflect.MethodDescriptor) string {
	opt := proto.GetExtension(m.Options(), actionpb.E_Action).(*actionpb.Action)
	return helpLine(string(m.Name()), opt.GetDescription())
}

func helpLine(label, help string) string {
	if help == "" {
		return label
	}
	return label + "  " + help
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
		var lines []string
		for i := 0; i < methods.Len(); i++ {
			m := methods.Get(i)
			if !m.IsStreamingClient() && !m.IsStreamingServer() {
				lines = append(lines, methodHelp(m))
			}
		}
		return a.ShowValue(lines, strings.Join(lines, "\n")+"\n")
	}
	m := methods.ByName(protoreflect.Name(args[1]))
	if m == nil || m.IsStreamingClient() || m.IsStreamingServer() {
		return invocation.UsageFailure("unknown unary method %s on %s", args[1], name)
	}
	if len(args) == 2 {
		lines := []string{methodHelp(m)}
		fields := m.Input().Fields()
		for i := 0; i < fields.Len(); i++ {
			field := fields.Get(i)
			kind := field.Kind().String()
			if field.Message() != nil {
				kind = string(field.Message().FullName())
			}
			if field.IsMap() {
				kind = "map"
			} else if field.IsList() {
				kind = "repeated " + kind
			}
			help := proto.GetExtension(field.Options(), actionpb.E_AgentFieldDescription).(string)
			lines = append(lines, helpLine(fmt.Sprintf("%s (%s)", field.JSONName(), kind), help))
		}
		return a.ShowValue(lines, strings.Join(lines, "\n")+"\n")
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
	return invocation.ShowProto(a.Invocation, []*dynamicpb.Message{out}, func(msg *dynamicpb.Message) (string, error) {
		raw, err := invocation.ProtoJSON(msg)
		return string(raw), err
	}, protojson.MarshalOptions{})
}
