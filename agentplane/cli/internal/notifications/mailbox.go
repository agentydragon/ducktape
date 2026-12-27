package notifications

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

// mailboxPage is the most entries one ReadMailbox call returns.
const mailboxPage = 100

const deliveryStatePrefix = "DELIVERY_STATE_"

const mailboxWaitPrefix = "MAILBOX_NOTICE_WAIT_"

// mailboxCall runs a command against the Session Dispatcher, which owns every Session's mailbox.
func (a *commands) mailboxCall(run func(context.Context, dispatcherpb.SessionDispatcherServiceClient, []string) error) func(*cobra.Command, []string) error {
	return invocation.GRPCCommand(a.Invocation, "SESSIONS", dispatcherpb.NewSessionDispatcherServiceClient, run)
}

func (a *commands) inboxCommand() *cobra.Command {
	return invocation.Group("inbox", "Inspect, read and acknowledge a Session inbox",
		"Calls the Session Dispatcher (AGENTPLANE_SESSIONS_URL). Reading is non-destructive; acknowledgement advances the handled prefix.",
		a.getInboxCommand(), a.readInboxCommand(), a.ackInboxCommand())
}

func (a *commands) getInboxCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "get SESSION_ID",
		Short: "Show one Session inbox",
		Long: `SessionDispatcherService.GetMailboxStatus. Reports the inbox's cursors, the latest notice and its delivery
state, and why the next notice has not been sent. Exit 5 when you may not read that Session's inbox.`,
		Args: cobra.ExactArgs(1),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			response, err := svc.GetMailboxStatus(ctx, &dispatcherpb.GetMailboxStatusRequest{SessionId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.MailboxStatus{response.GetStatus()}, mailboxStatusLine, notificationJSONOptions)
		}),
	}
}

func (a *commands) readInboxCommand() *cobra.Command {
	var after int64
	var limit int
	command := &cobra.Command{
		Use:   "read SESSION_ID [--after CURSOR] [--limit N]",
		Short: "Read one page of inbox entries",
		Long: `SessionDispatcherService.ReadMailbox. Reads are non-destructive and return one contiguous page.
Continue after the last returned entry's cursor. Text output prints each entry with its stored content
as given, event payloads and message bodies quoted; --json prints the full response. At most 100
entries per page.`,
		Args: cobra.ExactArgs(1),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			if after < 0 {
				return invocation.UsageFailure("--after must not be negative")
			}
			if limit < 1 || limit > mailboxPage {
				return invocation.UsageFailure("--limit must be between 1 and %d", mailboxPage)
			}
			response, err := svc.ReadMailbox(ctx, &dispatcherpb.ReadMailboxRequest{SessionId: args[0], AfterCursor: after, Limit: uint32(limit)})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.ReadMailboxResponse{response}, mailboxPageLine, notificationJSONOptions)
		}),
	}
	command.Flags().Int64Var(&after, "after", 0, "read entries with cursors greater than CURSOR")
	command.Flags().IntVar(&limit, "limit", mailboxPage, "maximum entries in this page (1-100)")
	return command
}

func (a *commands) ackInboxCommand() *cobra.Command {
	var through int64
	command := &cobra.Command{
		Use:   "ack SESSION_ID --through CURSOR",
		Short: "Acknowledge a handled inbox prefix",
		Long: `SessionDispatcherService.AcknowledgeMailbox. Acknowledgement covers every entry through the cursor. Read and
handle the whole contiguous prefix first. The cursor never moves backwards, and one beyond the inbox's last
entry is refused.`,
		Args: cobra.ExactArgs(1),
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			if !cmd.Flags().Changed("through") {
				return invocation.UsageFailure("--through is required")
			}
			if through < 0 {
				return invocation.UsageFailure("--through must not be negative")
			}
			return nil
		},
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			response, err := svc.AcknowledgeMailbox(ctx, &dispatcherpb.AcknowledgeMailboxRequest{SessionId: args[0], ThroughCursor: through})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return invocation.ShowProto(a.Invocation, []*dispatcherpb.Mailbox{response.GetMailbox()}, mailboxLine, notificationJSONOptions)
		}),
	}
	command.Flags().Int64Var(&through, "through", 0, "last cursor you have handled; required")
	return command
}

func mailboxLine(mailbox *dispatcherpb.Mailbox) (string, error) {
	if mailbox == nil || mailbox.GetMailboxId() == "" {
		return "", invocation.InvalidResponse("no inbox in the response")
	}
	return invocation.Fields(
		"inbox", mailbox.GetMailboxId(),
		"acknowledged", strconv.FormatInt(mailbox.GetAcknowledged(), 10),
		"covered", strconv.FormatInt(mailbox.GetCovered(), 10),
		"last", strconv.FormatInt(mailbox.GetLastCursor(), 10),
	), nil
}

func mailboxStatusLine(status *dispatcherpb.MailboxStatus) (string, error) {
	line, err := mailboxLine(status.GetMailbox())
	if err != nil {
		return "", err
	}
	line = invocation.Fields(
		line,
		"unannounced", strconv.FormatInt(status.GetUnannouncedCount(), 10),
		"unacknowledged", strconv.FormatInt(status.GetUnacknowledgedCount(), 10),
		"notice wait", invocation.EnumSuffix(status.GetWait().String(), mailboxWaitPrefix),
	)
	if status.GetNoticeDueAt() != nil {
		if err := status.GetNoticeDueAt().CheckValid(); err != nil {
			return "", invocation.InvalidResponse("notice_due_at: %v", err)
		}
		line = invocation.Fields(line, "notice due "+status.GetNoticeDueAt().AsTime().UTC().Format(time.RFC3339))
	}
	if notice := status.GetLatestNotice(); notice != nil {
		line += "\n" + invocation.Fields(
			"notice through", strconv.FormatInt(notice.GetThroughCursor(), 10),
			invocation.EnumSuffix(notice.GetState().String(), deliveryStatePrefix),
		)
		if notice.Reason != nil {
			line += invocation.Fields("", "reason "+strconv.Quote(notice.GetReason()))
		}
	}
	return line, nil
}

func mailboxPageLine(page *dispatcherpb.ReadMailboxResponse) (string, error) {
	summary, err := mailboxLine(page.GetMailbox())
	if err != nil {
		return "", err
	}
	lines := []string{summary}
	if len(page.GetEntries()) == 0 {
		lines = append(lines, "no entries in this page")
	}
	for _, entry := range page.GetEntries() {
		line, err := mailboxEntryLine(entry)
		if err != nil {
			return "", err
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n"), nil
}

// mailboxEntryLine prints an entry's provenance and its stored content as given.
func mailboxEntryLine(entry *dispatcherpb.MailboxEntry) (string, error) {
	if err := entry.GetCreatedAt().CheckValid(); err != nil {
		return "", invocation.InvalidResponse("entry %d created_at: %v", entry.GetCursor(), err)
	}
	head := invocation.Fields("entry "+strconv.FormatInt(entry.GetCursor(), 10), entry.GetCreatedAt().AsTime().UTC().Format(time.RFC3339))
	switch content := entry.GetContent().(type) {
	case *dispatcherpb.MailboxEntry_Event:
		event := content.Event
		line := invocation.Fields(head, "event "+event.GetProvider()+" "+strconv.Quote(event.GetSourceEventKey()))
		if len(event.GetSubscriptionIds()) > 0 {
			line += invocation.Fields("", "subscriptions "+strings.Join(event.GetSubscriptionIds(), ","))
		}
		return invocation.Fields(line, "payload "+strconv.Quote(string(event.GetPayload()))), nil
	case *dispatcherpb.MailboxEntry_Message:
		message := content.Message
		line := invocation.Fields(head, "message "+message.GetMessageId(),
			"from "+message.GetSender().GetName()+" in environment "+message.GetSenderEnvironmentName())
		if uid := message.GetSenderEnvironmentUid(); uid != "" {
			line += " (" + uid + ")"
		}
		if message.FromSession != nil {
			line += invocation.Fields("", "session "+strconv.Quote(message.GetFromSession()))
		}
		return invocation.Fields(line, "body "+strconv.Quote(message.GetBody())), nil
	default:
		return invocation.Fields(head, "unknown content"), nil
	}
}

func (a *commands) sendCommand() *cobra.Command {
	var body, bodyFile, fromSession, key string
	command := &cobra.Command{
		Use:   "send SESSION_ID {--body TEXT | --body-file FILE} [--from-session ID] [--key KEY]",
		Short: "Message another Session",
		Long: `SessionDispatcherService.AppendMailboxMessage: puts the text in the inbox of that Session, which notices it like
any entry. Your own Identity's Sessions take messages without a grant; for any other Session a
session_inbox_access rule bound to your Identity must allow send_message to its Sandbox, else exit 1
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

func (a *commands) messageCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "message ID",
		Short: "Follow a message you sent",
		Long: `SessionDispatcherService.GetMailboxMessage: whether a notice named it to the recipient (covered) and whether the
recipient acknowledged its inbox through it (acknowledged). The facts are independent, and neither says the
recipient did what you asked. Exit 5 for an unknown ID or a message another Identity sent; it never means the
message was not delivered.`,
		Args: cobra.ExactArgs(1),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			response, err := svc.GetMailboxMessage(ctx, &dispatcherpb.GetMailboxMessageRequest{MessageId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return a.showSentMessage(response.GetMessage())
		}),
	}
}

func (a *commands) showSentMessage(message *dispatcherpb.MailboxSentMessage) error {
	if message == nil && a.JSON() {
		return a.ShowValue(nil, "")
	}
	return invocation.ShowProto(a.Invocation, []*dispatcherpb.MailboxSentMessage{message}, sentMessageLine, notificationJSONOptions)
}

func sentMessageLine(message *dispatcherpb.MailboxSentMessage) (string, error) {
	if message == nil {
		return "", invocation.InvalidResponse("no message in the response")
	}
	acceptedAt := message.GetAcceptedAt()
	if acceptedAt != nil {
		if err := acceptedAt.CheckValid(); err != nil {
			return "", invocation.InvalidResponse("accepted_at: %v", err)
		}
	}
	line := invocation.Fields(message.GetMessageId(), "to session "+message.GetSessionId(),
		"accepted "+acceptedAt.AsTime().UTC().Format(time.RFC3339))
	if message.GetCovered() {
		line += "  covered"
	}
	if message.GetAcknowledged() {
		line += "  acknowledged"
	}
	return line, nil
}
