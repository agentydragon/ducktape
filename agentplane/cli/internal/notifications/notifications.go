package notifications

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const notificationsHelp = `All notification commands call
the Session Dispatcher, which owns every Session's inbox (its SessionDispatcherService entry in AGENTPLANE_RPC_SERVICES).

Subscriptions deliver notices to a Session inbox, so a long wait costs no turn; send puts a message in
another Session's inbox. Inbox reads are non-destructive; acknowledgement advances the handled prefix.
No command here reports an Action outcome; cancel removes a subscription and never cancels an Action.`

const (
	githubEventPrefix = "GITHUB_EVENT_NAME_"
	failureKindPrefix = "SOURCE_FAILURE_KIND_"
)

var notificationJSONOptions = protojson.MarshalOptions{EmitUnpopulated: true}

var (
	pullRequestPattern = regexp.MustCompile(`^([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#([1-9][0-9]*)$`)
	repositoryPattern  = regexp.MustCompile(`^([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)$`)
	commitSHAPattern   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func (a *commands) notificationsCommand() *cobra.Command {
	return invocation.Group("notifications", "Follow events, subscriptions and inboxes", notificationsHelp,
		invocation.Group("subscribe", "Subscribe to a source", `Creates a subscription for this Session's inbox.
Manage your subscriptions with agentplane notifications subscriptions. When you no longer need
updates from a watch you created, run agentplane notifications cancel ID.`,
			a.subscribeRequestCommand(), a.subscribeSessionCommand(),
			invocation.Group("github", "Subscribe to GitHub activity", "Follow pull requests, branches and commits.",
				a.subscribePullRequestCommand(), a.subscribeBranchCommand(), a.subscribeCommitCommand())),
		a.subscriptionsCommand(), a.subscriptionCommand(), a.renewCommand(), a.cancelSubscriptionCommand(),
		a.sendCommand())
}

func (a *commands) subscribeRequestCommand() *cobra.Command {
	var filename string
	command := &cobra.Command{
		Use:   "create --request-file FILE",
		Short: "Create a subscription from a protobuf JSON request",
		Long:  "Read a CreateSubscriptionRequest as protobuf JSON from FILE, or - for stdin. Supply sessionId, idempotencyKey and source; retry with the identical request.",
		Args:  cobra.NoArgs,
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, _ []string) error {
			data, err := a.ReadFile("--request-file", filename)
			if err != nil {
				return err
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
			return a.showSubscription(subscriptionView(response.GetSubscription()))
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

// parseEvents parses NAME[:ACTION[,ACTION]] filters. selectedEvents canonicalizes them after adding presets.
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
		}
		filters = append(filters, filter)
	}
	return filters, nil
}

func canonicalEvents(filters []*notificationspb.GitHubEventFilter) []*notificationspb.GitHubEventFilter {
	for _, filter := range filters {
		slices.Sort(filter.Actions)
		filter.Actions = slices.Compact(filter.Actions)
	}
	slices.SortFunc(filters, func(x, y *notificationspb.GitHubEventFilter) int {
		return cmp.Or(cmp.Compare(x.Event, y.Event), slices.Compare(x.Actions, y.Actions))
	})
	return slices.CompactFunc(filters, func(x, y *notificationspb.GitHubEventFilter) bool {
		return x.Event == y.Event && slices.Equal(x.Actions, y.Actions)
	})
}

// subscriptionKey derives the idempotency key from the source, so repeating a command returns the same
// subscription. The events are in canonical order, so their order and repeats do not change it.
func subscriptionKey(source *notificationspb.GitHubSource) string {
	canonical := fmt.Sprintf("github %s %s", source.GetRepository(), githubSubjectKey(source.GetSubject()))
	for _, filter := range source.GetEvents() {
		canonical += fmt.Sprintf(" %s:%s", filter.Event, strings.Join(filter.Actions, ","))
	}
	sum := sha256.Sum256([]byte(canonical))
	return "agentplane-" + hex.EncodeToString(sum[:16])
}

func githubSubjectKey(subject *notificationspb.GitHubSubject) string {
	switch kind := subject.GetSubject().(type) {
	case *notificationspb.GitHubSubject_PullRequest:
		return fmt.Sprintf("pull_request %d", kind.PullRequest.GetNumber())
	case *notificationspb.GitHubSubject_Branch:
		return "branch " + kind.Branch.GetName()
	case *notificationspb.GitHubSubject_Commit:
		return "commit " + kind.Commit.GetSha()
	default:
		return "unknown"
	}
}

func gitHubEvent(event notificationspb.GitHubEventName) *notificationspb.GitHubEventFilter {
	return &notificationspb.GitHubEventFilter{Event: event}
}

type githubInterests struct {
	feedback  bool
	conflicts bool
	lifecycle bool
	head      bool
	checks    bool
}

func (i githubInterests) filters() []*notificationspb.GitHubEventFilter {
	var filters []*notificationspb.GitHubEventFilter
	if i.feedback {
		filters = append(filters,
			gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_ISSUE_COMMENT),
			gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW),
			gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST_REVIEW_COMMENT),
		)
	}
	if i.conflicts {
		filters = append(filters, gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_MERGEABILITY_CHANGED))
	}
	if i.lifecycle {
		filters = append(filters, gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PULL_REQUEST))
	}
	if i.head {
		filters = append(filters, branchHeadEvents()...)
	}
	if i.checks {
		filters = append(filters, checkEvents()...)
	}
	return filters
}

func (i githubInterests) hasSelections() bool {
	return i.feedback || i.conflicts || i.lifecycle || i.head || i.checks
}

func selectedEvents(specs []string, interests githubInterests, defaultFilters []*notificationspb.GitHubEventFilter) ([]*notificationspb.GitHubEventFilter, error) {
	parsed, err := parseEvents(specs)
	if err != nil {
		return nil, err
	}
	if len(specs) == 0 && !interests.hasSelections() {
		return defaultFilters, nil
	}
	filters := append(interests.filters(), parsed...)
	return canonicalEvents(filters), nil
}

func checkEvents() []*notificationspb.GitHubEventFilter {
	return []*notificationspb.GitHubEventFilter{
		gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CHECK_RUN),
		gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_STATUS),
	}
}

func branchHeadEvents() []*notificationspb.GitHubEventFilter {
	return []*notificationspb.GitHubEventFilter{
		gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_PUSH),
		gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_CREATE),
		gitHubEvent(notificationspb.GitHubEventName_GITHUB_EVENT_NAME_DELETE),
	}
}

func addGitHubSubscriptionFlags(command *cobra.Command, events *[]string, checks *bool, checksHelp string, lifetime *optionalInt, key, session *string) {
	command.Flags().StringArrayVar(events, "event", nil, "repeatable GitHub event selector NAME[:ACTION[,ACTION]]")
	command.Flags().BoolVar(checks, "checks", false, checksHelp)
	command.Flags().Var(lifetime, "lifetime-days", "subscription lifetime in days (service default 7)")
	command.Flags().StringVar(key, "key", "", "idempotency key; derived from the source if absent")
	command.Flags().StringVar(session, "session", "", "Session ID, instead of AGENTPLANE_SESSION_ID")
}

func (a *commands) createGitHubSubscription(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, source *notificationspb.GitHubSource, key, sessionFlag string, lifetime optionalInt) error {
	if key == "" {
		key = subscriptionKey(source)
	}
	return a.createSubscription(ctx, svc, &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: source}}, key, sessionFlag, lifetime)
}

func (a *commands) subscribeSessionCommand() *cobra.Command {
	var key, recipient string
	var lifetime optionalInt
	var events []string
	var interests []notificationspb.SessionEventName
	command := &cobra.Command{
		Use:   "session SESSION_ID --event EVENT [--event EVENT]... [--session INBOX_SESSION_ID] [--key KEY] [--lifetime-days N]",
		Short: "Follow selected events on another Session in your inbox",
		Long: `Pass the exact protobuf enum name for each event:
  SESSION_EVENT_NAME_TURN_STARTED
  SESSION_EVENT_NAME_TURN_ENDED
  SESSION_EVENT_NAME_CLOSED
  SESSION_EVENT_NAME_FAILED
  SESSION_EVENT_NAME_STATUS_CHANGED (includes the initial snapshot)
Observations may coalesce, so short turns may be missed. Requires read access to the watched
Session and ownership of a different receiving Session.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.ExactArgs(1)(cmd, args); err != nil {
				return err
			}
			if len(events) == 0 {
				return invocation.UsageFailure("at least one --event is required")
			}
			interests = nil
			for _, name := range events {
				event := notificationspb.SessionEventName(notificationspb.SessionEventName_value[name])
				if event == notificationspb.SessionEventName_SESSION_EVENT_NAME_UNSPECIFIED {
					return invocation.UsageFailure("invalid Session event %q: pass an exact SessionEventName such as SESSION_EVENT_NAME_TURN_ENDED", name)
				}
				interests = append(interests, event)
			}
			return nil
		},
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			if key == "" {
				key = "session:" + args[0]
			}
			source := &notificationspb.Source{Provider: &notificationspb.Source_Session{
				Session: &notificationspb.SessionSource{SessionId: args[0], Events: interests},
			}}
			return a.createSubscription(ctx, svc, source, key, recipient, lifetime)
		}),
	}
	command.Flags().StringArrayVar(&events, "event", nil, "Session event to follow (required, repeatable)")
	command.Flags().Var(&lifetime, "lifetime-days", "subscription lifetime in days (service default 7)")
	command.Flags().StringVar(&key, "key", "", "idempotency key (default session:SESSION_ID)")
	command.Flags().StringVar(&recipient, "session", "", "receiving Session ID (default AGENTPLANE_SESSION_ID)")
	return command
}

func (a *commands) createSubscription(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, source *notificationspb.Source, key, sessionFlag string, lifetime optionalInt) error {
	sessionID, err := a.notificationSessionID(sessionFlag)
	if err != nil {
		return err
	}
	body := &notificationspb.CreateSubscriptionRequest{SessionId: sessionID, LifetimeDays: lifetime.value, IdempotencyKey: key, Source: source}
	response, err := svc.CreateSubscription(ctx, body)
	if err != nil {
		return invocation.GRPCFailure(ctx, err)
	}
	if response.GetSubscription().GetCancelled() {
		return invocation.ClientFailure(invocation.ExitConflict, "ALREADY_EXISTS",
			"idempotency key %s belongs to a cancelled subscription: pass a new --key", body.IdempotencyKey)
	}
	return a.showSubscription(subscriptionView(response.GetSubscription()))
}

func (a *commands) subscribePullRequestCommand() *cobra.Command {
	var events []string
	var feedback, conflicts, lifecycle, checks, pollAfterMerge bool
	var key, sessionFlag string
	var lifetime optionalInt
	command := &cobra.Command{
		Use:   "pr OWNER/REPO#NUMBER [--poll-after-merge] [--feedback] [--conflicts] [--lifecycle] [--checks] [--event NAME[:ACTION[,ACTION]]]...",
		Short: "Follow a pull request",
		Long: `SessionDispatcherService.CreateSubscription for a GitHub pull request, delivering to the inbox named by
AGENTPLANE_SESSION_ID or --session ID, which wins.
Subscribe first, then read the pull request's current state: this follows from creation, not from history.

With no interest flags, the service's pull-request defaults apply. Select any combination of --feedback
(comments and reviews), --conflicts (Agentplane-observed mergeability changes), --lifecycle (pull_request
events) and --checks (unfiltered check_run plus status facts). --checks includes check runs in progress and
allows the service to repair current check facts. Selections combine. --event adds a granular event filter
when used with an interest flag. By itself, it replaces the service defaults, for example --event
issue_comment:created or --event mergeability_changed. mergeability_changed takes no action suffix.
The idempotency key is derived from the source, so repeating the command returns the same subscription,
and a transient failure (3) is retried by running it again. Pass --key to override the derived key.
Exit 4 when a changed --lifetime-days (1-30, default 7) meets the same key, because renew changes the
lifetime. A cancelled subscription also exits 4, and requires a new --key.`,
		Args: cobra.ExactArgs(1),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			match := pullRequestPattern.FindStringSubmatch(args[0])
			if match == nil {
				return invocation.UsageFailure("want OWNER/REPO#NUMBER, got %q", args[0])
			}
			number, err := strconv.ParseInt(match[3], 10, 32)
			if err != nil {
				return invocation.UsageFailure("pull request number: %v", err)
			}
			filters, err := selectedEvents(events, githubInterests{
				feedback: feedback, conflicts: conflicts, lifecycle: lifecycle, checks: checks,
			}, nil)
			if err != nil {
				return err
			}
			repository := match[1] + "/" + match[2]
			source := &notificationspb.GitHubSource{
				Repository: repository,
				Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{
					PullRequest: &notificationspb.PullRequestSubject{Number: int32(number), PollAfterMerge: pollAfterMerge},
				}},
				Events: filters,
			}
			return a.createGitHubSubscription(ctx, svc, source, key, sessionFlag, lifetime)
		}),
	}
	command.Flags().BoolVar(&pollAfterMerge, "poll-after-merge", false, "continue periodic checks after merge; webhooks remain active either way")
	command.Flags().BoolVar(&feedback, "feedback", false, "include issue comments, reviews and inline review comments")
	command.Flags().BoolVar(&conflicts, "conflicts", false, "include Agentplane-observed mergeability changes")
	command.Flags().BoolVar(&lifecycle, "lifecycle", false, "include pull_request lifecycle events")
	addGitHubSubscriptionFlags(command, &events, &checks, "include all observed check_run states and commit statuses", &lifetime, &key, &sessionFlag)
	return command
}

func (a *commands) subscribeBranchCommand() *cobra.Command {
	var head, checks bool
	var events []string
	var key, sessionFlag string
	var lifetime optionalInt
	command := &cobra.Command{
		Use:   "branch OWNER/REPO NAME [--head] [--checks] [--event NAME[:ACTION[,ACTION]]]...",
		Short: "Follow a branch",
		Long: `Follow a branch by name. With no flags, subscribe to push, create and delete events. --head selects
those same ref events. They also enable Agentplane's periodic current-head observation. --checks selects
unfiltered check_run and status webhook activity. The flags combine, so --checks alone follows CI activity
without ref events. Branch and commit CI activity is webhook-backed and is not periodically repaired.
--event adds granular selectors with interest flags and replaces the defaults when used alone.`,
		Args: cobra.ExactArgs(2),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			match := repositoryPattern.FindStringSubmatch(args[0])
			if match == nil {
				return invocation.UsageFailure("want OWNER/REPO, got %q", args[0])
			}
			filters, err := selectedEvents(events, githubInterests{head: head, checks: checks}, branchHeadEvents())
			if err != nil {
				return err
			}
			source := &notificationspb.GitHubSource{
				Repository: match[1] + "/" + match[2],
				Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_Branch{
					Branch: &notificationspb.BranchSubject{Name: args[1]},
				}},
				Events: filters,
			}
			return a.createGitHubSubscription(ctx, svc, source, key, sessionFlag, lifetime)
		}),
	}
	command.Flags().BoolVar(&head, "head", false, "include push, create and delete events and current-head observations")
	addGitHubSubscriptionFlags(command, &events, &checks, "include check_run and status webhook activity", &lifetime, &key, &sessionFlag)
	return command
}

func (a *commands) subscribeCommitCommand() *cobra.Command {
	var checks bool
	var events []string
	var key, sessionFlag string
	var lifetime optionalInt
	command := &cobra.Command{
		Use:   "commit OWNER/REPO SHA [--checks] [--event NAME[:ACTION[,ACTION]]]...",
		Short: "Follow a commit",
		Long: `Follow a full, lowercase 40-character commit SHA. With no flags, the service's commit defaults apply.
--checks explicitly selects unfiltered check_run and status webhook activity. Branch and commit CI activity
is webhook-backed and is not periodically repaired. --event adds granular selectors with --checks and
replaces the defaults when used alone.`,
		Args: cobra.ExactArgs(2),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			match := repositoryPattern.FindStringSubmatch(args[0])
			if match == nil {
				return invocation.UsageFailure("want OWNER/REPO, got %q", args[0])
			}
			if !commitSHAPattern.MatchString(args[1]) {
				return invocation.UsageFailure("want a full lowercase 40-character commit SHA, got %q", args[1])
			}
			filters, err := selectedEvents(events, githubInterests{checks: checks}, nil)
			if err != nil {
				return err
			}
			source := &notificationspb.GitHubSource{
				Repository: match[1] + "/" + match[2],
				Subject: &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_Commit{
					Commit: &notificationspb.CommitSubject{Sha: args[1]},
				}},
				Events: filters,
			}
			return a.createGitHubSubscription(ctx, svc, source, key, sessionFlag, lifetime)
		}),
	}
	addGitHubSubscriptionFlags(command, &events, &checks, "include check_run and status webhook activity", &lifetime, &key, &sessionFlag)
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
		Short: "List this Session's subscriptions",
		Long:  "List the Session's subscriptions in revision order. To continue, pass the last version as --after.",
		Args:  cobra.NoArgs,
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, _ []string) error {
			session, err := a.notificationSessionID(a.target)
			if err != nil {
				return err
			}
			fetch := func(after string, _ int) ([]*notificationspb.Subscription, error) {
				request := &dispatcherpb.ListSubscriptionsRequest{SessionId: session}
				if after != "" {
					version, err := strconv.ParseInt(after, 10, 64)
					if err != nil || version < 0 {
						return nil, invocation.UsageFailure("--after requires a nonnegative subscription version")
					}
					request.AfterVersion = version
				}
				page, err := svc.ListSubscriptions(ctx, request)
				if err != nil {
					return nil, invocation.GRPCFailure(ctx, err)
				}
				var out []*notificationspb.Subscription
				for _, sub := range page.GetSubscriptions() {
					out = append(out, subscriptionView(sub))
				}
				return out, nil
			}
			cursor := func(sub *notificationspb.Subscription) string { return strconv.FormatInt(sub.GetVersion(), 10) }
			return invocation.ShowProtoPages(a.Invocation, limit, after, fetch, cursor, subscriptionLine, notificationJSONOptions)
		}),
	}
	command.Flags().IntVar(&limit, "limit", invocation.DefaultLimit, "stop after this many items; 0 is unlimited")
	command.Flags().StringVar(&after, "after", "", "continue after this subscription version")
	command.Flags().StringVar(&a.target, "session", "", "Session ID (default AGENTPLANE_SESSION_ID)")
	return command
}

func (a *commands) subscriptionCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "subscription ID",
		Short: "Show one subscription",
		Long:  "SessionDispatcherService.GetSubscription: its source, version and expiry. Exit 5 if it is not this Session's.",
		Args:  cobra.ExactArgs(1),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			session, err := a.notificationSessionID(a.target)
			if err != nil {
				return err
			}
			response, err := svc.GetSubscription(ctx, &dispatcherpb.GetSubscriptionRequest{SessionId: session, SubscriptionId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return a.showSubscription(subscriptionView(response.GetSubscription()))
		}),
	}
	command.Flags().StringVar(&a.target, "session", "", "Session ID (default AGENTPLANE_SESSION_ID)")
	return command
}

func (a *commands) renewCommand() *cobra.Command {
	var lifetime optionalInt
	command := &cobra.Command{
		Use:   "renew ID [--lifetime-days N]",
		Short: "Extend a subscription",
		Long: `SessionDispatcherService.GetSubscription, then RenewSubscription with the version just read and the lifetime (1-30 days,
default 7). A version that changed in between exits 4: read the subscription and decide again.`,
		Args: cobra.ExactArgs(1),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			session, err := a.notificationSessionID(a.target)
			if err != nil {
				return err
			}
			current, err := svc.GetSubscription(ctx, &dispatcherpb.GetSubscriptionRequest{SessionId: session, SubscriptionId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			update := &dispatcherpb.RenewSubscriptionRequest{Subscription: &dispatcherpb.SubscriptionRef{SessionId: session, SubscriptionId: args[0]}, Version: current.GetSubscription().GetVersion(), LifetimeDays: lifetime.value}
			response, err := svc.RenewSubscription(ctx, update)
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return a.showSubscription(subscriptionView(response.GetSubscription()))
		}),
	}
	command.Flags().Var(&lifetime, "lifetime-days", "new lifetime in days (service default 7)")
	command.Flags().StringVar(&a.target, "session", "", "Session ID (default AGENTPLANE_SESSION_ID)")
	return command
}

func (a *commands) cancelSubscriptionCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "cancel ID",
		Short: "Cancel a subscription",
		Long: `SessionDispatcherService.CancelSubscription. Idempotent. It does not cancel an Action, and accepted notices stay in
the inbox.`,
		Args: cobra.ExactArgs(1),
		RunE: a.mailboxCall(func(ctx context.Context, svc dispatcherpb.SessionDispatcherServiceClient, args []string) error {
			session, err := a.notificationSessionID(a.target)
			if err != nil {
				return err
			}
			response, err := svc.CancelSubscription(ctx, &dispatcherpb.CancelSubscriptionRequest{SessionId: session, SubscriptionId: args[0]})
			if err != nil {
				return invocation.GRPCFailure(ctx, err)
			}
			return a.showSubscription(subscriptionView(response.GetSubscription()))
		}),
	}
	command.Flags().StringVar(&a.target, "session", "", "Session ID (default AGENTPLANE_SESSION_ID)")
	return command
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
			{"checks", github.GetCheckRuns()},
			{"statuses", github.GetCommitStatuses()},
			{"reviews", github.GetReviews()},
			{"conversation comments", github.GetIssueComments()},
			{"inline comments", github.GetReviewComments()},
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
	case *notificationspb.Source_Session:
		return "session " + provider.Session.GetSessionId()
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

type commands struct {
	*invocation.Invocation
	target string
}

func Command(in *invocation.Invocation) *cobra.Command {
	return (&commands{Invocation: in}).notificationsCommand()
}
