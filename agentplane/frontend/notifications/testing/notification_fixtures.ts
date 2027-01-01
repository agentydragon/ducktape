import { create, enumFromJson, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { liveRpcWatch, publishStreams, rpcWatch } from "../../testing/network";
import { rpcRoute, UNANSWERED, type Route } from "../../testing/fetch_mock";
import { frontendConfigFlags } from "../../testing/frontend_config_routes";
import { SceneFlags } from "../../testing/scene_flags";
import { HOUR, timestampAgo } from "../../testing/clock";
import {
  ACTION_REQUEST_ID,
  ARCHIVED_SESSION,
  DELIVERY_FAILED_SESSION,
  IDLE_SESSION,
  ONE_UNPROCESSED_SESSION,
  RUNNING_SESSION,
  THREE_UNPROCESSED_SESSION,
  UNNAMED_STOPPED_SESSION,
} from "../../sessions/testing/session_ids";
import {
  DeliveryState,
  DeliveryStateSchema,
  MailboxEntrySchema,
  MailboxNoticeWait,
  type MailboxStatusSchema,
  type MailboxSubscriptionSchema,
  SessionDispatcherService,
} from "../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { SourceFailureKind, type SubscriptionSchema } from "../../../subscriptions/api/notifications_pb";

type MailboxStatusInit = MessageInitShape<typeof MailboxStatusSchema>;

// The Dispatcher's entries for the Sessions with notifications, as FollowMailbox frames.
const mailboxEvent = (cursor: number, provider: string, sourceEventKey: string, payload: object) =>
  create(MailboxEntrySchema, {
    cursor: BigInt(cursor),
    createdAt: timestampAgo(0),
    content: {
      case: "event",
      value: { provider, sourceEventKey, payload: new TextEncoder().encode(JSON.stringify(payload)) },
    },
  });

const retainedMailboxes: Map<string, { status: MailboxStatusInit; entries: ReturnType<typeof mailboxEvent>[] }> =
  new Map();

export function setRetainedMailbox(sessionId: string, state: string, reason: string | null): void {
  // The archived Thread has two entries after acknowledgement. Only the first is covered by the notice.
  const entries = [
    mailboxEvent(740, "github", "delivery-740", { event: "pull_request", action: "opened" }),
    mailboxEvent(741, "github", "delivery-741", { event: "issue_comment", action: "created" }),
  ];
  const covered = entries[0].cursor;
  retainedMailboxes.set(sessionId, {
    entries,
    status: {
      mailbox: {
        sessionId,
        mailboxId: "retained-inbox",
        lastCursor: entries[1].cursor,
        acknowledged: 739n,
        covered,
      },
      unacknowledgedCount: BigInt(entries.length),
      unannouncedCount: 1n,
      latestNotice: {
        throughCursor: covered,
        state: enumFromJson(DeliveryStateSchema, state),
        reason: reason ?? undefined,
      },
    },
  });
}

// The Dispatcher's mailbox status for each session that shows a badge.
function mailboxStatusFixture(session: string, extra: boolean): MailboxStatusInit | undefined {
  const showExtra = extra && session === IDLE_SESSION;
  const admitted = { throughCursor: 7n, state: DeliveryState.RUNNER_ADMITTED };
  const mailbox = (cursors: { last: number; acknowledged?: number; covered?: number }) => ({
    sessionId: session,
    mailboxId: `mailbox-${session}`,
    lastCursor: BigInt(cursors.last),
    acknowledged: BigInt(cursors.acknowledged ?? 0),
    covered: BigInt(cursors.covered ?? 0),
  });
  const statusBySession: Record<string, MailboxStatusInit> = {
    [IDLE_SESSION]: {
      mailbox: mailbox({ last: showExtra ? 10 : 9, acknowledged: 4, covered: 7 }),
      unannouncedCount: showExtra ? 3n : 2n,
      unacknowledgedCount: showExtra ? 6n : 5n,
      latestNotice: admitted,
      noticeDueAt: timestampAgo(-5000),
      wait: MailboxNoticeWait.DEBOUNCE,
    },
    [UNNAMED_STOPPED_SESSION]: {
      mailbox: mailbox({ last: 3, acknowledged: 1, covered: 1 }),
      unannouncedCount: 2n,
      unacknowledgedCount: 2n,
      noticeDueAt: timestampAgo(-60000),
      wait: MailboxNoticeWait.DEBOUNCE,
    },
    [RUNNING_SESSION]: {
      mailbox: mailbox({ last: 2, covered: 2 }),
      unacknowledgedCount: 2n,
      latestNotice: { throughCursor: 2n, state: DeliveryState.FAILED, reason: "runner unavailable" },
    },
    [THREE_UNPROCESSED_SESSION]: {
      mailbox: mailbox({ last: 3 }),
      unannouncedCount: 2n,
      unacknowledgedCount: 3n,
      latestNotice: admitted,
    },
    [ONE_UNPROCESSED_SESSION]: {
      mailbox: mailbox({ last: 1, covered: 1 }),
      unacknowledgedCount: 1n,
      latestNotice: admitted,
    },
    [DELIVERY_FAILED_SESSION]: {
      mailbox: mailbox({ last: 1 }),
      unannouncedCount: 1n,
      unacknowledgedCount: 1n,
      latestNotice: { throughCursor: 1n, state: DeliveryState.FAILED, reason: "runner unreachable" },
    },
  };
  return retainedMailboxes.get(session)?.status ?? statusBySession[session];
}

function mailboxStatusFrames(
  session: string,
  extra: boolean
): MessageInitShape<typeof SessionDispatcherService.method.watchMailboxStatus.output>[] {
  return [
    create(SessionDispatcherService.method.watchMailboxStatus.output, {
      frame: { case: "status", value: mailboxStatusFixture(session, extra)! },
    }),
  ];
}

// Mailbox entry contents are opaque bytes; the page prints them as text.
function mailboxEntryFrames(
  session: string,
  afterCursor: bigint,
  extra: boolean
): MessageInitShape<typeof SessionDispatcherService.method.followMailbox.output>[] {
  const showExtra = extra && session === IDLE_SESSION;
  const action = (cursor: number, state: string) =>
    mailboxEvent(cursor, "actions", `${ACTION_REQUEST_ID}/${cursor}`, { state });
  const github = (cursor: number, event: string, actionName: string, conclusion?: string) =>
    mailboxEvent(cursor, "github", `delivery-${cursor}`, { event, action: actionName, conclusion });
  const entries =
    retainedMailboxes.get(session)?.entries ??
    (session === IDLE_SESSION
      ? [
          action(5, "decision pending"),
          github(6, "check_run", "completed", "success"),
          github(7, "issue_comment", "created"),
          action(8, "running"),
          action(9, "succeeded"),
          ...(showExtra ? [github(10, "workflow_run", "completed")] : []),
        ]
      : session === UNNAMED_STOPPED_SESSION
        ? [github(2, "check_run", "completed", "failure"), github(3, "pull_request", "synchronize")]
        : session === RUNNING_SESSION
          ? [action(1, "decision pending"), action(2, "running")]
          : []);
  return [
    ...entries
      .filter((entry) => entry.cursor > afterCursor)
      .map((entry) => ({ frame: { case: "entry" as const, value: entry } })),
    { frame: { case: "caughtUp" as const, value: {} } },
  ];
}

function pullRequest(number: number) {
  return { subject: { case: "pullRequest" as const, value: { number } } };
}

function githubSource(repository: string, number: number) {
  return { provider: { case: "github" as const, value: { repository, subject: pullRequest(number) } } };
}

function subscriptionExamples() {
  const githubSubscription = (
    id: string,
    repository: string,
    number: number,
    kind?: SourceFailureKind,
    cancelled = false
  ) => ({
    id,
    source: githubSource(repository, number),
    cancelled,
    expiresAt: timestampAgo(cancelled ? HOUR : -HOUR),
    lastSuccessAt: timestampAgo(60000),
    github: {
      access: [
        {
          appId: 42n,
          installationId: 11n,
          repositoryId: 102n,
          lastSuccessAt: timestampAgo(60000),
          ...(kind
            ? {
                errorKind: kind,
                error:
                  kind === SourceFailureKind.RATE_LIMITED
                    ? "GitHub rate limited (HTTP 429)"
                    : "GitHub App access unavailable (HTTP 403)",
                errorSince: timestampAgo(30000),
                errorObservedAt: timestampAgo(10000),
                retryAt: timestampAgo(-60000),
              }
            : {}),
        },
      ],
      subject: { repositoryId: 102n, subject: pullRequest(number), lastSuccessAt: timestampAgo(60000) },
      ...(number === 2
        ? {
            issueComments: {
              errorKind: SourceFailureKind.ACCESS_DENIED,
              error: "Conversation comments denied (HTTP 403)",
              errorSince: timestampAgo(30000),
              errorObservedAt: timestampAgo(10000),
              retryAt: timestampAgo(-60000),
            },
            reviewComments: { lastSuccessAt: timestampAgo(60000) },
          }
        : {}),
    },
  });
  return [
    {
      id: "subscription-one",
      source: { provider: { case: "actions" as const, value: { requestId: ACTION_REQUEST_ID } } },
      expiresAt: timestampAgo(-HOUR),
      lastSuccessAt: timestampAgo(60000),
      nextSourceCheckAt: timestampAgo(-30000),
    },
    githubSubscription("subscription-two", "test-owner/test-repository", 42, undefined, true),
    githubSubscription("subscription-failure-1", "owner/repo", 1, SourceFailureKind.RATE_LIMITED),
    githubSubscription("subscription-failure-2", "owner/repo", 2, SourceFailureKind.ACCESS_DENIED),
  ];
}

function dispatcherSubscriptionFrames(
  session: string
): MessageInitShape<typeof SessionDispatcherService.method.watchSubscriptions.output>[] | undefined {
  if (session !== IDLE_SESSION) return undefined;
  const watch = (
    version: number,
    state: string,
    fields: Omit<MessageInitShape<typeof MailboxSubscriptionSchema>, "$typeName" | "$unknown">
  ) => ({
    frame: {
      case: "upsert" as const,
      value: {
        subscriptionId: `00000000-0000-4000-8000-00000000000${version}`,
        sessionId: session,
        source: githubSource(`test-owner/dispatcher-${state}`, version),
        version: BigInt(version),
        expiresAt: timestampAgo(-2 * HOUR),
        ...fields,
      },
    },
  });
  const examples = subscriptionExamples();
  return [
    watch(1, "accepted", { accepted: true, decisionCursor: 3n }),
    watch(2, "pending", {}),
    watch(3, "rejected", { accepted: false, decisionCursor: 4n }),
    watch(4, "expired", { accepted: true, decisionCursor: 5n, expiresAt: timestampAgo(HOUR) }),
    watch(5, "cancelled", { accepted: true, decisionCursor: 6n, cancelled: true }),
    watch(6, "session", {
      accepted: true,
      source: { provider: { case: "session", value: { sessionId: "9e6262ed-2325-4574-9789-1218250775c1" } } },
    }),
    ...examples.map((row, index) =>
      watch(index + 7, "example", {
        subscriptionId: row.id,
        source: row.source,
        expiresAt: row.expiresAt,
        cancelled: "cancelled" in row && row.cancelled,
        accepted: true,
      })
    ),
    { frame: { case: "providerStatus" as const, value: { subscriptions: [acceptedStatus(), ...examples] } } },
    { frame: { case: "caughtUp" as const, value: {} } },
  ];
}

// The accepted Dispatcher subscription has a GitHub access error; the provider has not picked
// up the pending one, so it is absent.
function acceptedStatus(): MessageInitShape<typeof SubscriptionSchema> {
  return {
    id: "00000000-0000-4000-8000-000000000001",
    source: githubSource("test-owner/dispatcher-accepted", 1),
    lastSuccessAt: timestampAgo(20 * 60000),
    nextSourceCheckAt: timestampAgo(-60000),
    errorKind: SourceFailureKind.ACCESS_DENIED,
    error: "GitHub App access unavailable (HTTP 403)",
    errorSince: timestampAgo(10 * 60000),
    errorObservedAt: timestampAgo(30000),
    github: {
      access: [
        {
          appId: 42n,
          installationId: 12n,
          repositoryId: 201n,
          lastSuccessAt: timestampAgo(20 * 60000),
          errorKind: SourceFailureKind.ACCESS_DENIED,
          error: "GitHub App access unavailable (HTTP 403)",
          errorSince: timestampAgo(10 * 60000),
          errorObservedAt: timestampAgo(30000),
          retryAt: timestampAgo(-60000),
        },
      ],
    },
  };
}

export const notificationFlags: SceneFlags<
  "notificationStatusUnavailable" | "notificationStreamDropped" | "notificationExtraEntry"
> = new SceneFlags();

export function addNotificationEntry(): void {
  notificationFlags.set("notificationExtraEntry");
  publishStreams(SessionDispatcherService.method.watchMailboxStatus);
  publishStreams(SessionDispatcherService.method.followMailbox);
}

// Fail each Notification status watch once, then leave retries unanswered until the outage ends.
const droppedNotificationStreams = new Set<string>();
const noMailbox = (message: string): never => {
  throw new ConnectError(message, Code.NotFound);
};

/** Dispatcher routes and their outage/retry state for notification fixtures. */
export const notificationRoutes: Route[] = [
  rpcRoute(SessionDispatcherService.method.watchMailboxStatus, (input, signal) => {
    const session = input.sessionId;
    if (mailboxStatusFixture(session, notificationFlags.has("notificationExtraEntry")) === undefined)
      return noMailbox("unknown Session");
    const unavailable = notificationFlags.has("notificationStatusUnavailable");
    const drop = unavailable || notificationFlags.has("notificationStreamDropped");
    if (!drop) droppedNotificationStreams.delete(session);
    else if (droppedNotificationStreams.has(session)) return UNANSWERED;
    else droppedNotificationStreams.add(session);
    return liveRpcWatch(
      SessionDispatcherService.method.watchMailboxStatus,
      unavailable ? [] : mailboxStatusFrames(session, notificationFlags.has("notificationExtraEntry")),
      () => mailboxStatusFrames(session, notificationFlags.has("notificationExtraEntry")),
      signal,
      drop
    );
  }),
  rpcRoute(SessionDispatcherService.method.followMailbox, (input, signal) => {
    const session = input.sessionId;
    if (mailboxStatusFixture(session, notificationFlags.has("notificationExtraEntry")) === undefined)
      return noMailbox("unknown Session");
    const unavailable = notificationFlags.has("notificationStatusUnavailable");
    const after = input.afterCursor;
    return liveRpcWatch(
      SessionDispatcherService.method.followMailbox,
      unavailable ? [] : mailboxEntryFrames(session, after, notificationFlags.has("notificationExtraEntry")),
      () => mailboxEntryFrames(session, after, notificationFlags.has("notificationExtraEntry")),
      signal,
      unavailable
    );
  }),
  rpcRoute(SessionDispatcherService.method.watchSubscriptions, (input, signal) => {
    if (frontendConfigFlags.has("authoredThreads"))
      return rpcWatch(
        [
          {
            frame: {
              case: "upsert" as const,
              value: {
                subscriptionId: "authored-subscription",
                version: 1n,
                source: {
                  provider: {
                    case: "threads" as const,
                    value: { threadId: input.sessionId === ARCHIVED_SESSION ? "past" : "demo" },
                  },
                },
                accepted: true,
                cancelled: input.sessionId === ARCHIVED_SESSION,
              },
            },
          },
          create(SessionDispatcherService.method.watchSubscriptions.output, {
            frame: { case: "caughtUp" as const, value: {} },
          }),
        ],
        signal
      );
    const frames = dispatcherSubscriptionFrames(input.sessionId);
    if (frames === undefined) return noMailbox("unknown Session");
    // Every fixture row has a version, so a resumed watch has caught up.
    return rpcWatch(
      input.afterVersion === 0n
        ? frames
        : [
            create(SessionDispatcherService.method.watchSubscriptions.output, {
              frame: { case: "caughtUp", value: {} },
            }),
          ],
      signal
    );
  }),
];
