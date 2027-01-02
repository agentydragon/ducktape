package cli

import (
	"io"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/actions"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/environments"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/notifications"
	sessiondispatcher "github.com/agentydragon/ducktape/agentplane/cli/internal/session_dispatcher"
	"github.com/spf13/cobra"
)

type app struct{ *invocation.Invocation }

func newApp(getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) *app {
	return &app{Invocation: invocation.New(getenv, stdin, stdout, stderr)}
}

// Execute runs one command line with the supplied environment and streams.
func Execute(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	return newApp(getenv, stdin, stdout, stderr).execute(args)
}
func (a *app) execute(args []string) int { return a.Execute(a.root(), args) }

const rootHelp = `agentplane calls the Action Service, Session Dispatcher and History Service APIs. Notifications and egress rules use gRPC through local sidecar routes.
The environments group reads the EnvironmentService discovery API. It adds no authority and keeps
no state. The guide command reads the shared docs service (AGENTPLANE_DOCS_URL). Every other command
calls a service listed in AGENTPLANE_RPC_SERVICES, ProtoJSON of agentplane.cli.config.RpcServices:
{"services":[{"name":"sessions","service":"FULL_PROTO_NAME","url":"http://HOST:PORT"},...]}. When
AGENTPLANE_<NAME>_CREDENTIAL is set for an entry, the CLI sends it as bearer metadata. A command fails
alone with exit 2 when its service is not listed.

API commands print compact ProtoJSON: one value for a unary response, or one per line for a list.
The guide command prints Markdown. stdout is the answer and stderr the diagnostics; after exit 1-5
stdout is empty except when a waiting command prints the last receipt. Nothing depends on a terminal.

Exit status is the platform's answer, never a payload's: an Action that succeeded exits 0 whatever
its result says (a script's exit code, an MCP isError).

  0       success
  1       refused or invalid, or an unclassified error: report, do not retry unchanged
  2       usage or configuration error, found before any request
  3       transient (unreachable, deadline, rate limit, draining): retry a read; reconcile a write by its ID
  4       conflict: repeated idempotency key, stale subscription version, cancelled key
  5       not found, or not owned by this account
  10      --timeout elapsed before the condition held; the current receipt is on stdout
  11      Action denied          12  failed without a result    13  cancelled
  14      execution_unknown: check the effects, never replay
  16      cancel: too_late, dispatch was already claimed
  17      cancel: already_finished
  128+N   ended by signal N; request outcome may be unknown`

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use:           "agentplane",
		Short:         "Call Agentplane APIs and discover Environments",
		Long:          rootHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE:          invocation.RequireSubcommand,
	}
	root.SetOut(a.Stdout())
	root.SetErr(a.Stderr())
	root.CompletionOptions.DisableDefaultCmd = true
	a.BindFlags(root)
	root.AddCommand(a.rpcCommand(), a.guideCommand(), actions.Command(a.Invocation), sessiondispatcher.Command(a.Invocation), notifications.Command(a.Invocation), a.egressCommand(), environments.Command(a.Invocation))
	return root
}
