package notifications

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

// mailboxCall runs a command against the Session Dispatcher, which owns every Session's mailbox.
func (a *commands) mailboxCall(run func(context.Context, dispatcherpb.SessionDispatcherServiceClient, []string) error) func(*cobra.Command, []string) error {
	return invocation.GRPCCommand(a.Invocation, dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName, dispatcherpb.NewSessionDispatcherServiceClient, run)
}

func (a *commands) sendCommand() *cobra.Command {
	var body, bodyFile, fromSession, key string
	command := &cobra.Command{
		Use:   "send SESSION_ID {--body TEXT | --body-file FILE} [--from-session ID] [--key KEY]",
		Short: "Message another Session",
		Long: `SessionDispatcherService.AppendMailboxMessage: puts the text in the inbox of that Session, which notices it like
any entry. Your own Identity's Sessions take messages without a grant; for any other Session a
Session grant bound to your Identity must allow send_inbox_message to the Session's Identity, else exit 1
(PERMISSION_DENIED). The text is sent as given, from --body or --body-file (- reads stdin). --from-session is
the label of the Session you write from, so the recipient can answer you; it defaults to AGENTPLANE_SESSION_ID,
and nothing verifies it.

Without --key a random idempotency key is generated and written to stderr before the request. Retry a
failed or uncertain send with --key KEY and the same message: the Dispatcher answers with the message it
already accepted. The key with another message exits 4. Exit 5 when there is no such Session or you may not
reach it. Exit 3 is UNAVAILABLE (retry with the key) or RESOURCE_EXHAUSTED (too many of your messages there
await acknowledgement: wait, do not send more).`,
		Args: cobra.ExactArgs(1),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			message := &dispatcherpb.MailboxMessage{IdempotencyKey: key, Body: body}
			if bodyFile != "" {
				text, err := a.ReadFile("--body-file", bodyFile)
				if err != nil {
					return err
				}
				message.Body = string(text)
			}
			if fromSession == "" && a.Getenv("AGENTPLANE_SESSION_ID") != "" {
				own, err := a.notificationSessionID("")
				if err != nil {
					return err
				}
				fromSession = own
			}
			if fromSession != "" {
				message.FromSession = &fromSession
			}
			if message.IdempotencyKey == "" {
				message.IdempotencyKey = uuid.NewString()
				a.AnnounceKey(message.IdempotencyKey)
			}
			response, err := svc.AppendMailboxMessage(ctx, &dispatcherpb.AppendMailboxMessageRequest{SessionId: args[0], Message: message})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.MailboxEntry{response.GetEntry()}, sentEntryLine(args[0]), notificationJSONOptions)
		}),
	}
	command.Flags().StringVar(&body, "body", "", "the message text")
	command.Flags().StringVar(&bodyFile, "body-file", "", "read the message text from FILE; - reads stdin")
	command.MarkFlagsOneRequired("body", "body-file")
	command.MarkFlagsMutuallyExclusive("body", "body-file")
	command.Flags().StringVar(&fromSession, "from-session", "", "your Session's label; defaults to AGENTPLANE_SESSION_ID")
	command.Flags().StringVar(&key, "key", "", "idempotency key; generated and printed on stderr if absent")
	return command
}

// sentEntryLine reports the message entry a send created or found.
func sentEntryLine(sessionID string) func(*dispatcherpb.MailboxEntry) (string, error) {
	return func(entry *dispatcherpb.MailboxEntry) (string, error) {
		if entry.GetMessage() == nil {
			return "", invocation.InvalidResponse("no message in the response")
		}
		if err := entry.GetCreatedAt().CheckValid(); err != nil {
			return "", invocation.InvalidResponse("accepted_at: %v", err)
		}
		return invocation.Fields(entry.GetMessage().GetMessageId(), "to session "+sessionID,
			"accepted "+entry.GetCreatedAt().AsTime().UTC().Format(time.RFC3339)), nil
	}
}
