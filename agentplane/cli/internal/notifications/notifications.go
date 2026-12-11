package notifications

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	notificationdocs "github.com/agentydragon/ducktape/agentplane/notification_service/docs"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const notificationsHelp = `Subscriptions call the Notification Service (AGENTPLANE_NOTIFICATIONS_GRPC_URL; optional AGENTPLANE_NOTIFICATIONS_GRPC_CREDENTIAL bearer). Inbox, send and message commands call
the Session Dispatcher, which owns every Session's inbox (AGENTPLANE_SESSIONS_URL; optional AGENTPLANE_SESSIONS_CREDENTIAL bearer).

Subscriptions deliver notices to a Session inbox, so a long wait costs no turn; send puts a message in
another Session's inbox. Inbox reads are non-destructive; acknowledgement advances the handled prefix.
No command here reports an Action outcome; cancel removes a subscription and never cancels an Action.`

const (
	githubEventPrefix = "GITHUB_EVENT_NAME_"
	failureKindPrefix = "SOURCE_FAILURE_KIND_"
)

func (a *commands) notificationCall(run func(context.Context, notificationspb.NotificationsClient, []string) error) func(*cobra.Command, []string) error {
	return invocation.GRPCCommand(a.Invocation, "NOTIFICATIONS_GRPC", notificationspb.NewNotificationsClient, run)
}

var notificationJSONOptions = protojson.MarshalOptions{EmitUnpopulated: true}

var pullRequestPattern = regexp.MustCompile(`^([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#([1-9][0-9]*)$`)

func (a *commands) notificationsCommand() *cobra.Command {
	return invocation.Group("notifications", "Follow events, subscriptions and inboxes", notificationsHelp,
		&cobra.Command{
			Use:   "guide [subscriptions|inbox|github|messages]",
			Short: "Read a Notification workflow guide",
			Args:  cobra.MaximumNArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				name := "llms.txt"
				if len(args) == 1 {
					guides := map[string]string{"subscriptions": "subscriptions.md", "inbox": "inbox_handling.md", "github": "github.md", "messages": "messages.md"}
					var ok bool
					if name, ok = guides[args[0]]; !ok {
						return invocation.UsageFailure("unknown notifications guide %q", args[0])
					}
				}
				content, err := notificationdocs.Agents.ReadFile("agents/" + name)
				if err != nil {
					return err
				}
				_, err = fmt.Fprint(a.Stdout(), string(content))
				return err
			},
		},
		invocation.Group("subscribe", "Subscribe to a source", "Creates a subscription for this Session's inbox.",
			a.subscribeRequestCommand(),
			invocation.Group("github", "Subscribe to GitHub activity", "Only pull requests (`pr`) have a dedicated command.", a.subscribePullRequestCommand())),
		a.inboxCommand(), a.subscriptionsCommand(), a.subscriptionCommand(), a.renewCommand(), a.cancelSubscriptionCommand(),
		a.sendCommand(), a.messageCommand())
}

func (a *commands) subscribeRequestCommand() *cobra.Command {
	var filename string
	command := &cobra.Command{
		Use:   "create --request-file FILE",
		Short: "Create a subscription from a protobuf JSON request",
		Long:  "Read a CreateSubscriptionRequest as protobuf JSON from FILE, or - for stdin. Supply sessionId, idempotencyKey and source; retry with the identical request.",
		Args:  cobra.NoArgs,
		RunE: a.notificationCall(func(ctx context.Context, svc notificationspb.NotificationsClient, _ []string) error {
			var data []byte
			var err error
			if filename == "-" {
				data, err = io.ReadAll(a.Stdin())
			} else {
				data, err = os.ReadFile(filename)
			}
			if err != nil {
				return invocation.UsageFailure("--request-file: %v", err)
			}
			var request notificationspb.CreateSubscriptionRequest
			if err := protojson.Unmarshal(data, &request); err != nil {
				return invocation.UsageFailure("--request-file: %v", err)
			}
			response, err := svc.CreateSubscription(ctx, &request)
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			if response.GetSubscription().GetCancelled() {
				return invocation.ClientFailure(invocation.ExitConflict, "ALREADY_EXISTS", "idempotency key %s belongs to a cancelled subscription: use a new key", request.GetIdempotencyKey())
			}
			return a.showSubscription(response.GetSubscription())
		}),
	}
	command.Flags().StringVar(&filename, "request-file", "", "protobuf JSON request file; - reads stdin")
	_ = command.MarkFlagRequired("request-file")
	return command
}

// optionalInt is an int32 flag that records whether it was given.
type optionalInt struct{ value *int32 }

func (o *optionalInt) Set(text string) error {
	number, err := strconv.ParseInt(text, 10, 32)
	if err == nil {
		o.value = proto.Int32(int32(number))
	}
	return err
}

func (o *optionalInt) String() string {
	if o.value == nil {
		return ""
	}
	return strconv.Itoa(int(*o.value))
}

func (o *optionalInt) Type() string { return "int" }

func (a *commands) notificationSessionID(flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	sessionID := a.Getenv("AGENTPLANE_SESSION_ID")
	if sessionID == "" {
		return "", invocation.UsageFailure("no Session: set AGENTPLANE_SESSION_ID or pass --session ID")
	}
	return sessionID, nil
}

// parseEvents reads NAME[:ACTION[,ACTION]] filters into their canonical order.
func parseEvents(specs []string) ([]*notificationspb.GitHubEventFilter, error) {
	var filters []*notificationspb.GitHubEventFilter
	for _, spec := range specs {
		name, actions, hasActions := strings.Cut(spec, ":")
		event := notificationspb.GitHubEventName(notificationspb.GitHubEventName_value[githubEventPrefix+strings.ToUpper(name)])
		if name == "" || event == notificationspb.GitHubEventName_GITHUB_EVENT_NAME_UNSPECIFIED {
			return nil, invocation.UsageFailure("--event wants NAME[:ACTION[,ACTION]] with a GitHub event name such as issue_comment, got %q", spec)
		}
		if event == notificationspb.GitHubEventName_GITHUB_EVENT_NAME_MERGEABILITY_CHANGED && hasActions {
			return nil, invocation.UsageFailure("--event mergeability_changed does not accept actions")
		}
		filter := &notificationspb.GitHubEventFilter{Event: event}
		if actions != "" {
			filter.Actions = strings.Split(actions, ",")
			slices.Sort(filter.Actions)
			filter.Actions = slices.Compact(filter.Actions)
		}
		filters = append(filters, filter)
	}
	slices.SortFunc(filters, func(x, y *notificationspb.GitHubEventFilter) int {
		return cmp.Or(cmp.Compare(x.Event, y.Event), slices.Compare(x.Actions, y.Actions))
	})
	return slices.CompactFunc(filters, func(x, y *notificationspb.GitHubEventFilter) bool {
		return x.Event == y.Event && slices.Equal(x.Actions, y.Actions)
	}), nil
}

// subscriptionKey derives the idempotency key from the source, so repeating a command returns the same
// subscription. The events are in canonical order, so their order and repeats do not change it.
func subscriptionKey(repository string, number int32, events []*notificationspb.GitHubEventFilter) string {
	canonical := fmt.Sprintf("github %s pull_request %d", repository, number)
	for _, filter := range events {
		canonical += fmt.Sprintf(" %s:%s", filter.Event, strings.Join(filter.Actions, ","))
	}
	sum := sha256.Sum256([]byte(canonical))
	return "agentplane-" + hex.EncodeToString(sum[:16])
}

func (a *commands) subscribePullRequestCommand() *cobra.Command {
	var events []string
	var key, sessionFlag string
	var lifetime optionalInt
	command := &cobra.Command{
		Use:   "pr OWNER/REPO#NUMBER [--event NAME[:ACTION[,ACTION]]]...",
		Short: "Follow a pull request",
		Long: `Notifications.CreateSubscription for a GitHub pull request, delivering to the inbox named by
AGENTPLANE_SESSION_ID or --session ID, which wins.
Subscribe first, then read the pull request's current state: this follows from creation, not from history.

By default, pull-request subscriptions include mergeability_changed, which reports the initial
conflicted state and later MERGEABLE/CONFLICTING transitions. --event replaces the default events (for example
--event issue_comment:created or --event mergeability_changed) rather than adding to them.
mergeability_changed takes no action suffix. The idempotency key is derived from the source, so
repeating the command returns the same subscription, and a transient failure (3) is retried by
running it again; --key overrides the key.
Exit 4 when a changed --lifetime-days (1-30, default 7) meets the same key (renew changes the
lifetime), and when the key belongs to a cancelled subscription (pass a new --key).`,
		Args: cobra.ExactArgs(1),
		RunE: a.notificationCall(func(ctx context.Context, svc notificationspb.NotificationsClient, args []string) error {
			match := pullRequestPattern.FindStringSubmatch(args[0])
			if match == nil {
				return invocation.UsageFailure("want OWNER/REPO#NUMBER, got %q", args[0])
			}
			number, err := strconv.ParseInt(match[3], 10, 32)
			if err != nil {
				return invocation.UsageFailure("pull request number: %v", err)
			}
			filters, err := parseEvents(events)
			if err != nil {
				return err
			}
			sessionID, err := a.notificationSessionID(sessionFlag)
			if err != nil {
				return err
			}
			body := &notificationspb.CreateSubscriptionRequest{SessionId: sessionID}
			repository := match[1] + "/" + match[2]
			body.IdempotencyKey = key
			if body.IdempotencyKey == "" {
				body.IdempotencyKey = subscriptionKey(repository, int32(number), filters)
			}
			body.LifetimeDays = lifetime.value
			body.Source = &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: &notificationspb.GitHubSource{
				Repository: repository,
				Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{
					PullRequest: &notificationspb.PullRequestSubject{Number: int32(number)},
				}},
				Events: filters,
			}}}
			response, err := svc.CreateSubscription(ctx, body)
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			if response.GetSubscription().GetCancelled() {
				return invocation.ClientFailure(invocation.ExitConflict, "ALREADY_EXISTS",
					"idempotency key %s belongs to a cancelled subscription: pass a new --key", body.IdempotencyKey)
			}
			return a.showSubscription(response.GetSubscription())
		}),
	}
	command.Flags().StringArrayVar(&events, "event", nil, "NAME[:ACTION[,ACTION]]; replaces defaults; repeatable; mergeability_changed has no actions")
	command.Flags().Var(&lifetime, "lifetime-days", "subscription lifetime in days (service default 7)")
	command.Flags().StringVar(&key, "key", "", "idempotency key; derived from the source if absent")
	command.Flags().StringVar(&sessionFlag, "session", "", "Session ID, instead of AGENTPLANE_SESSION_ID")
	return command
}

func (a *commands) showSubscription(subscription *notificationspb.Subscription) error {
	if subscription == nil && a.JSON() {
		return a.ShowValue(nil, "")
	}
	return invocation.ShowProto(a.Invocation, []*notificationspb.Subscription{subscription}, subscriptionLine, notificationJSONOptions)
}

func (a *commands) subscriptionsCommand() *cobra.Command {
	var limit int
	var after string
	command := &cobra.Command{
		Use:   "subscriptions",
		Short: "List this account's subscriptions",
		Long: `Notifications.ListSubscriptions, following server pages (128) until --limit items (default 50; 0 is unlimited).
To continue, pass the last item's id as --after.`,
		Args: cobra.NoArgs,
		RunE: a.notificationCall(func(ctx context.Context, svc notificationspb.NotificationsClient, _ []string) error {
			fetch := func(after string, _ int) ([]*notificationspb.Subscription, error) {
				request := &notificationspb.ListSubscriptionsRequest{}
				if after != "" {
					request.AfterId = proto.String(after)
				}
				response, err := svc.ListSubscriptions(ctx, request)
				if err != nil {
					return nil, invocation.GRPCFailure(ctx, err)
				}
				return response.GetSubscriptions(), nil
			}
			return invocation.ShowProtoPages(a.Invocation, limit, after, fetch, (*notificationspb.Subscription).GetId, subscriptionLine, notificationJSONOptions)
		}),
	}
	command.Flags().IntVar(&limit, "limit", invocation.DefaultLimit, "stop after this many items; 0 is unlimited")
	command.Flags().StringVar(&after, "after", "", "continue after this subscription id")
	return command
}

func (a *commands) subscriptionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "subscription ID",
		Short: "Show one subscription",
		Long:  "Notifications.GetSubscription: its source, version, expiry and any source error. Exit 5 if it is not this account's.",
		Args:  cobra.ExactArgs(1),
		RunE: a.notificationCall(func(ctx context.Context, svc notificationspb.NotificationsClient, args []string) error {
			response, err := svc.GetSubscription(ctx, &notificationspb.GetSubscriptionRequest{SubscriptionId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return a.showSubscription(response.GetSubscription())
		}),
	}
}

func (a *commands) renewCommand() *cobra.Command {
	var lifetime optionalInt
	command := &cobra.Command{
		Use:   "renew ID [--lifetime-days N]",
		Short: "Extend a subscription",
		Long: `Notifications.GetSubscription, then RenewSubscription with the version just read and the lifetime (1-30 days,
default 7). A version that changed in between exits 4: read the subscription and decide again.`,
		Args: cobra.ExactArgs(1),
		RunE: a.notificationCall(func(ctx context.Context, svc notificationspb.NotificationsClient, args []string) error {
			current, err := svc.GetSubscription(ctx, &notificationspb.GetSubscriptionRequest{SubscriptionId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			update := &notificationspb.RenewSubscriptionRequest{SubscriptionId: args[0], Version: current.GetSubscription().GetVersion(), LifetimeDays: lifetime.value}
			response, err := svc.RenewSubscription(ctx, update)
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return a.showSubscription(response.GetSubscription())
		}),
	}
	command.Flags().Var(&lifetime, "lifetime-days", "new lifetime in days (service default 7)")
	return command
}

func (a *commands) cancelSubscriptionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "cancel ID",
		Short: "Cancel a subscription",
		Long: `Notifications.CancelSubscription. Idempotent. It does not cancel an Action, and accepted notices stay in
the inbox.`,
		Args: cobra.ExactArgs(1),
		RunE: a.notificationCall(func(ctx context.Context, svc notificationspb.NotificationsClient, args []string) error {
			response, err := svc.CancelSubscription(ctx, &notificationspb.CancelSubscriptionRequest{SubscriptionId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return a.showSubscription(response.GetSubscription())
		}),
	}
}

// readBody reads --body-file: a file, or stdin for -.
func (a *commands) readBody(path string) (string, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(a.Stdin())
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return "", invocation.UsageFailure("--body-file: %v", err)
	}
	return string(data), nil
}

func subscriptionLine(subscription *notificationspb.Subscription) (string, error) {
	if subscription == nil {
		return "", invocation.InvalidResponse("no subscription in the response")
	}
	line := invocation.Fields(subscription.Id, sourceLabel(subscription.Source), "v"+strconv.FormatInt(subscription.GetVersion(), 10))
	if subscription.ExpiresAt != nil {
		if err := subscription.ExpiresAt.CheckValid(); err != nil {
			return "", invocation.InvalidResponse("expires_at: %v", err)
		}
		line = invocation.Fields(line, "expires "+subscription.ExpiresAt.AsTime().UTC().Format(time.RFC3339))
	}
	if subscription.Cancelled {
		line += "  cancelled"
	}
	if subscription.ErrorKind != nil {
		line += "  error " + invocation.EnumSuffix(subscription.ErrorKind.String(), failureKindPrefix)
	}
	if github := subscription.GetGithub(); github != nil {
		for _, grant := range github.GetAccess() {
			line = invocation.Fields(line, githubHealth(fmt.Sprintf("access[%d]", grant.GetInstallationId()), grant))
		}
		if v := github.GetSubject(); v != nil {
			line = invocation.Fields(line, githubHealth("subject", v))
		}
		for _, component := range []struct {
			name   string
			status *notificationspb.GitHubRefreshStatus
		}{
			{"checks", github.GetCheckRuns()}, {"statuses", github.GetCommitStatuses()}, {"reviews", github.GetReviews()},
		} {
			if component.status != nil {
				line = invocation.Fields(line, githubHealth(component.name, component.status))
			}
		}
	}

	return line, nil
}

// Each GitHub observation is refreshed independently; a successful read is timestamped,
// not a claim that no later event was missed. --json retains the full service response.
func githubHealth(name string, s interface {
	GetLastSuccessAt() *timestamppb.Timestamp
	GetErrorKind() notificationspb.SourceFailureKind
	GetError() string
	GetRetryAt() *timestamppb.Timestamp
},
) string {
	state := "not yet checked"
	if at := s.GetLastSuccessAt(); at != nil {
		state = "ok at " + at.AsTime().UTC().Format(time.RFC3339)
	}
	if kind := s.GetErrorKind(); kind != 0 {
		state = invocation.EnumSuffix(kind.String(), failureKindPrefix)
	}
	if msg := s.GetError(); msg != "" {
		state += ": " + msg
	}
	if at := s.GetRetryAt(); at != nil {
		state += "; retry " + at.AsTime().UTC().Format(time.RFC3339)
	}
	return name + ": " + state
}

func sourceLabel(source *notificationspb.Source) string {
	switch provider := source.GetProvider().(type) {
	case *notificationspb.Source_Actions:
		return "actions " + provider.Actions.GetRequestId()
	case *notificationspb.Source_Github:
		return fmt.Sprintf("github %s %s", provider.Github.GetRepository(), subjectLabel(provider.Github.GetSubject()))
	default:
		return "unknown source"
	}
}

func subjectLabel(subject *notificationspb.GitHubSubject) string {
	switch kind := subject.GetSubject().(type) {
	case *notificationspb.GitHubSubject_PullRequest:
		return fmt.Sprintf("pull_request:%d", kind.PullRequest.GetNumber())
	case *notificationspb.GitHubSubject_Issue:
		return fmt.Sprintf("issue:%d", kind.Issue.GetNumber())
	case *notificationspb.GitHubSubject_Branch:
		return "branch:" + kind.Branch.GetName()
	case *notificationspb.GitHubSubject_Commit:
		return "commit:" + kind.Commit.GetSha()
	default:
		return "unknown subject"
	}
}

type commands struct{ *invocation.Invocation }

func Command(in *invocation.Invocation) *cobra.Command {
	return (&commands{Invocation: in}).notificationsCommand()
}
