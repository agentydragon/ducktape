package invocation

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/cli/cliconfig"

	"github.com/spf13/cobra"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func RequireSubcommand(cmd *cobra.Command, _ []string) error {
	fmt.Fprint(cmd.ErrOrStderr(), cmd.UsageString())
	return UsageFailure("%s needs a command", cmd.CommandPath())
}

func Group(use, short, long string, children ...*cobra.Command) *cobra.Command {
	command := &cobra.Command{Use: use, Short: short, Long: long, Args: cobra.NoArgs, RunE: RequireSubcommand}
	command.AddCommand(children...)
	return command
}

// GRPCCommand connects one live command to the listed entry serving `service`, a full proto service name, and gives
// its handler the invocation deadline.
// TODO: Drive simple unary commands and their help from the service descriptors.
// Share agent-facing method and field descriptions with Actions, but select CLI methods
// independently. Keep endpoint selection, credentials and deadlines here.
func GRPCCommand[C any](
	a *Invocation, service string, newClient func(grpc.ClientConnInterface) C, run func(context.Context, C, []string) error,
) func(*cobra.Command, []string) error {
	return func(_ *cobra.Command, args []string) error {
		name, entry, err := a.rpcServiceByProtoName(service)
		if err != nil {
			return err
		}
		return a.withGRPC(name, entry, func(ctx context.Context, connection *grpc.ClientConn) error {
			return run(ctx, newClient(connection), args)
		})
	}
}

// WithRPCService runs a reflected RPC command using the service listed under alias.
func (a *Invocation) WithRPCService(alias string, run func(context.Context, *grpc.ClientConn, protoreflect.FullName) error) error {
	entry, service, err := a.rpcServiceByAlias(alias)
	if err != nil {
		return err
	}
	return a.withGRPC(alias, entry, func(ctx context.Context, connection *grpc.ClientConn) error {
		return run(ctx, connection, service)
	})
}

func (a *Invocation) withGRPC(name string, entry *cliconfig.RpcService, run func(context.Context, *grpc.ClientConn) error) error {
	connection, err := a.connect(name, entry)
	if err != nil {
		return err
	}
	defer connection.Close()
	ctx, cancel := a.Deadline()
	defer cancel()
	return run(ctx, connection)
}
