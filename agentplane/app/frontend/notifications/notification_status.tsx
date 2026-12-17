/** Read-only, Session-addressed inbox diagnostics. Payloads and acknowledgement remain private. */
import { Accordion, Divider, Drawer, Group, Paper, ScrollArea, Select, Stack, Text } from "@mantine/core";
import { toJson } from "@bufbuild/protobuf";
import { TimestampSchema, timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { useEffect, useMemo, useState, type JSX } from "react";
import {
  SourceFailureKind,
  type GitHubAccessStatus,
  type GitHubRefreshStatus,
  type GitHubSubject,
  type GitHubSubjectStatus,
  type Source,
  type Subscription,
} from "../../../notification_service/api/notifications/notifications_pb";
import {
  DeliveryState,
  MailboxNoticeWait,
  type MailboxEntry,
  type MailboxStatus,
  type MailboxSubscription,
} from "../../../session_dispatcher/dispatcher/api/session/session_dispatcher_pb";
import { clockTime, isoTime, timeAgo } from "../ui/format_time";
import type { StreamConnection } from "../transport/stream_reader";
import {
  useWatchDeltaCollection,
  type CollectionConfig,
  type CollectionWatchHandlers,
  type DeltaCollectionFrame,
} from "../transport/watch_collection";
import {
  dispatcherSubscriptionState,
  followDispatcherSubscriptions,
  hasProviderStatus,
  providerStatusIds,
} from "./dispatcher_subscriptions";
import { followNotificationWatch, followProviderSubscriptionStatus } from "./inbox_watch";
import { followMailboxEntries, followMailboxStatus } from "./mailbox_watch";

type SubscriptionFilter = "not-cancelled" | "active" | "expired" | "cancelled" | "all";

const SUBSCRIPTIONS: Pick<CollectionConfig<Subscription, never>, "kind" | "key"> = {
  kind: "Notification subscription",
  key: (subscription) => subscription.id,
};
const PROVIDER_STATUS: Pick<CollectionConfig<Subscription, never>, "kind" | "key"> = {
  kind: "Provider subscription status",
  key: (subscription) => subscription.id,
};

function iso(value: Timestamp | undefined): string | undefined {
  return value ? (toJson(TimestampSchema, value) as string) : undefined;
}
function time(value: Timestamp | undefined): string {
  const text = iso(value);
  return text ? `${timeAgo(text)} (${isoTime(text)})` : "unknown";
}
function words(value: string): string {
  return value
    .replace(/^SOURCE_FAILURE_KIND_/, "")
    .toLowerCase()
    .replaceAll("_", " ");
}
function SharedRefresh({
  label,
  state,
}: {
  label: string;
  state: GitHubAccessStatus | GitHubSubjectStatus | GitHubRefreshStatus;
}): JSX.Element {
  return (
    <Text size="xs" c={state.error ? "red" : "dimmed"}>
      {label}: {state.error ?? (state.lastSuccessAt ? `last success ${time(state.lastSuccessAt)}` : "not yet observed")}
      {state.errorSince ? ` · since ${time(state.errorSince)}` : ""}
      {state.errorObservedAt ? ` · last observed ${time(state.errorObservedAt)}` : ""}
      {state.retryAt ? ` · retry ${time(state.retryAt)}` : ""}
      {state.refreshingUntil ? ` · refresh lease until ${time(state.refreshingUntil)}` : ""}
    </Text>
  );
}
function subjectLabel(subject: GitHubSubject | undefined): string {
  switch (subject?.subject.case) {
    case "pullRequest":
      return `pull request ${subject.subject.value.number}`;
    case "issue":
      return `issue ${subject.subject.value.number}`;
    case "branch":
      return `branch ${subject.subject.value.name}`;
    case "commit":
      return `commit ${subject.subject.value.sha}`;
    default:
      return "event";
  }
}
function sourceLabel(source: Source | undefined): string {
  switch (source?.provider.case) {
    case "actions":
      return `Action ${source.provider.value.requestId}`;
    case "github":
      return `${source.provider.value.repository} · ${subjectLabel(source.provider.value.subject)}`;
    default:
      return "Unknown source";
  }
}
function isPullRequestSubscription(subscription: Subscription): boolean {
  const subject =
    subscription.source?.provider.case === "github" ? subscription.source.provider.value.subject : undefined;
  return subject?.subject.case === "pullRequest";
}
function subscriptionLabel(sub: Subscription): string {
  if (sub.cancelled) return "cancelled";
  if (sub.expired) return "expired";
  const failure =
    sub.errorKind ??
    sub.github?.access.find((access) => access.errorKind !== undefined)?.errorKind ??
    sub.github?.subject?.errorKind;
  if (failure !== undefined) return words(SourceFailureKind[failure] ?? "unknown");
  if (sub.github?.access.some((access) => !access.currentlyValid)) return "GitHub access not validated";
  return "no current source error";
}
/**
 * A subscription's source health as the Notification Service reports it. `expiry` leads the schedule line; a provider
 * status for a Dispatcher watch has none, since the Dispatcher owns its lifecycle.
 */
function SourceHealth({ sub, expiry }: { sub: Subscription; expiry: string | null }): JSX.Element {
  const check = sub.nextSourceCheckAt
    ? `${sub.error ? "retry" : "next source check"} ${time(sub.nextSourceCheckAt)}`
    : null;
  const schedule = [expiry, check].filter((part) => part !== null).join(" · ");
  return (
    <>
      {schedule !== "" && (
        <Text size="xs" c="dimmed">
          {schedule.charAt(0).toUpperCase() + schedule.slice(1)}
        </Text>
      )}
      <Text size="xs" c="dimmed">
        {sub.lastSuccessAt
          ? `Last successful processing: ${time(sub.lastSuccessAt)}`
          : "No successful processing recorded"}
      </Text>
      {sub.github?.access.map((access) => (
        <Stack gap={0} key={`${access.appId}/${access.installationId}/${access.repositoryId}`}>
          <SharedRefresh
            label={`Shared GitHub access · repository ${access.repositoryId} · installation ${access.installationId}`}
            state={access}
          />
          <Text size="xs" c="dimmed">
            {access.currentlyValid ? `Validated until ${time(access.validUntil)}` : "Access not currently validated"}
          </Text>
        </Stack>
      ))}
      {sub.github?.subject && (
        <SharedRefresh
          label={`Shared GitHub subject · ${subjectLabel(sub.github.subject.subject)}`}
          state={sub.github.subject}
        />
      )}
      {sub.github?.checkRuns && <SharedRefresh label="Shared check runs" state={sub.github.checkRuns} />}
      {sub.github?.commitStatuses && <SharedRefresh label="Shared commit statuses" state={sub.github.commitStatuses} />}
      {sub.github?.reviews && <SharedRefresh label="Shared reviews" state={sub.github.reviews} />}
      {isPullRequestSubscription(sub) && sub.github?.issueComments && (
        <SharedRefresh label="Shared conversation comments" state={sub.github.issueComments} />
      )}
      {isPullRequestSubscription(sub) && sub.github?.reviewComments && (
        <SharedRefresh label="Shared inline review comments" state={sub.github.reviewComments} />
      )}
      {sub.error && (
        <Text c="red" size="sm">
          Source: {sub.error}
          {sub.errorSince ? ` · since ${time(sub.errorSince)}` : ""}
          {sub.errorObservedAt ? ` · last observed ${time(sub.errorObservedAt)}` : ""}
        </Text>
      )}
    </>
  );
}
const MAX_TIMEOUT_MS = 2 ** 31 - 1;
function matchesFilter(filter: SubscriptionFilter, state: "active" | "expired" | "cancelled" | "rejected"): boolean {
  return filter === "all" || (filter === "not-cancelled" ? state !== "cancelled" : filter === state);
}
/** Most characters of an entry's stored content shown; the rest is cut. */
const CONTENT_PREVIEW = 300;
/** Most entries after the acknowledged cursor shown. */
const ENTRIES_SHOWN = 100;

/** An entry's stored bytes as the text they hold, cut to a preview. */
function storedText(content: string | Uint8Array): string {
  const text = typeof content === "string" ? content : new TextDecoder().decode(content);
  return text.length > CONTENT_PREVIEW ? `${text.slice(0, CONTENT_PREVIEW)}…` : text;
}

function entryLabel(entry: MailboxEntry): { title: string; content: string } {
  switch (entry.content.case) {
    case "event":
      return {
        title: `${entry.content.value.provider} · ${entry.content.value.sourceEventKey}`,
        content: storedText(entry.content.value.payload),
      };
    case "message": {
      const message = entry.content.value;
      return {
        title: `Message from ${message.sender?.name ?? "unknown sender"} (Environment ${message.senderEnvironmentName})`,
        content: storedText(message.body),
      };
    }
    default:
      return { title: "Unknown inbox entry", content: "" };
  }
}

function noticeFailed(status: MailboxStatus): boolean {
  const state = status.latestNotice?.state;
  return (
    state === DeliveryState.FAILED || state === DeliveryState.CANCELLED_IN_DISPATCHER || state === DeliveryState.UNKNOWN
  );
}

function InboxDetails({
  sessionId,
  filter,
  requiredEnvironmentDeleted,
}: {
  sessionId: string;
  filter: SubscriptionFilter;
  requiredEnvironmentDeleted: boolean;
}): JSX.Element {
  // undefined until the Dispatcher answers; null for a Session without a mailbox.
  const [status, setStatus] = useState<MailboxStatus | null | undefined>(undefined);
  const [statusConnection, setStatusConnection] = useState<StreamConnection>(() => ({
    phase: "connecting",
    since: Date.now(),
  }));
  const [entries, setEntries] = useState<ReadonlyMap<bigint, MailboxEntry>>(new Map());
  const [entriesConnection, setEntriesConnection] = useState<StreamConnection>(() => ({
    phase: "connecting",
    since: Date.now(),
  }));
  // Entries start after the cursor the Session had acknowledged when its status first arrived.
  const [entriesAfter, setEntriesAfter] = useState<bigint | null>(null);
  const [dispatcherSubscriptions, setDispatcherSubscriptions] = useState<ReadonlyMap<string, MailboxSubscription>>(
    new Map()
  );
  // Without Dispatcher subscriptions (legacy phase) its retrying watch does not count as a disconnection.
  const [dispatcherNone, setDispatcherNone] = useState(false);
  const [dispatcherConnection, setDispatcherConnection] = useState<StreamConnection>(() => ({
    phase: "connecting",
    since: Date.now(),
  }));
  const [now, setNow] = useState(Date.now);
  const subscriptionsFollow = useMemo(
    () => (handlers: CollectionWatchHandlers<DeltaCollectionFrame<Subscription>>) =>
      followNotificationWatch(sessionId, handlers),
    [sessionId]
  );
  const { items: subscriptionItems, connection: subscriptionsConnection } = useWatchDeltaCollection(
    SUBSCRIPTIONS,
    subscriptionsFollow,
    false
  );
  const subscriptions = useMemo(
    () => new Map((subscriptionItems ?? []).map((subscription) => [subscription.id, subscription] as const)),
    [subscriptionItems]
  );
  useEffect(() => {
    setStatus(undefined);
    setEntriesAfter(null);
    setStatusConnection({ phase: "connecting", since: Date.now() });
    return followMailboxStatus(
      sessionId,
      (next) => {
        setStatus(next);
        if (next) setEntriesAfter((held) => held ?? next.mailbox?.acknowledged ?? BigInt(0));
      },
      setStatusConnection
    );
  }, [sessionId]);
  useEffect(() => {
    setEntries(new Map());
    setEntriesConnection({ phase: "connecting", since: Date.now() });
    if (entriesAfter === null) return undefined;
    return followMailboxEntries(
      sessionId,
      entriesAfter,
      (entry) => setEntries((held) => new Map(held).set(entry.cursor, entry)),
      setEntriesConnection
    );
  }, [sessionId, entriesAfter]);
  useEffect(() => {
    setDispatcherSubscriptions(new Map());
    setDispatcherNone(false);
    setDispatcherConnection({ phase: "connecting", since: Date.now() });
    return followDispatcherSubscriptions(
      sessionId,
      (subscription) => {
        setDispatcherNone(false);
        setDispatcherSubscriptions((held) => new Map(held).set(subscription.subscriptionId, subscription));
      },
      () => {
        setDispatcherNone(true);
        setDispatcherSubscriptions(new Map());
      },
      setDispatcherConnection
    );
  }, [sessionId]);
  // Re-render when the next Dispatcher watch expires; the Dispatcher sends no update then.
  useEffect(() => {
    const next = Math.min(
      ...[...dispatcherSubscriptions.values()]
        .flatMap((subscription) =>
          !subscription.cancelled && subscription.expiresAt ? [timestampMs(subscription.expiresAt)] : []
        )
        .filter((expiry) => expiry > now)
    );
    if (!Number.isFinite(next)) return undefined;
    // Longer delays overflow `setTimeout` and fire at once; a 30-day watch takes two timers.
    const timer = window.setTimeout(() => setNow(Date.now()), Math.min(next - now, MAX_TIMEOUT_MS));
    return () => window.clearTimeout(timer);
  }, [dispatcherSubscriptions, now]);
  // A stable key: a version bump on a held row keeps the same watch.
  const providerIds = providerStatusIds(dispatcherSubscriptions.values(), now).join(",");
  const providerFollow = useMemo(
    () =>
      providerIds === ""
        ? null
        : (handlers: CollectionWatchHandlers<DeltaCollectionFrame<Subscription>>) =>
            followProviderSubscriptionStatus(providerIds.split(","), handlers),
    [providerIds]
  );
  const { items: providerItems, connection: providerConnection } = useWatchDeltaCollection(
    PROVIDER_STATUS,
    providerFollow,
    false
  );
  const providerStatus = useMemo(
    () => new Map((providerItems ?? []).map((subscription) => [subscription.id, subscription] as const)),
    [providerItems]
  );
  const connections = [
    statusConnection,
    subscriptionsConnection,
    ...(status ? [entriesConnection] : []),
    ...(dispatcherNone ? [] : [dispatcherConnection]),
    // The provider watch reopens whenever the ID set changes; only a failed one is a disconnection.
    ...(providerFollow !== null && providerConnection.phase === "reconnecting" ? [providerConnection] : []),
  ];
  const live = connections.filter((connection) => connection.phase === "live").length === connections.length;
  const reconnecting = connections.some((connection) => connection.phase === "reconnecting");
  if (status === null) return <Text size="sm">No inbox for Session {sessionId}.</Text>;
  if (!status)
    return (
      <Text size="sm">{reconnecting ? "Reconnecting to notification status…" : "Loading notification status…"}</Text>
    );
  const mailbox = status.mailbox;
  const acknowledged = mailbox?.acknowledged ?? BigInt(0);
  const covered = mailbox?.covered ?? BigInt(0);
  const afterAcknowledgement = [...entries.values()]
    .filter((entry) => entry.cursor > acknowledged)
    .sort((a, b) => (a.cursor < b.cursor ? -1 : a.cursor > b.cursor ? 1 : 0));
  const ordered = afterAcknowledgement.slice(0, ENTRIES_SHOWN);
  const more = afterAcknowledgement.length > ENTRIES_SHOWN;
  const shown = [...subscriptions.values()].filter((sub) =>
    matchesFilter(filter, sub.cancelled ? "cancelled" : sub.expired ? "expired" : "active")
  );
  const shownDispatcher = [...dispatcherSubscriptions.values()]
    .map((sub) => ({ sub, state: dispatcherSubscriptionState(sub, now) }))
    .filter(({ state }) =>
      matchesFilter(filter, state === "cancelled" || state === "expired" || state === "rejected" ? state : "active")
    );
  const notice = status.latestNotice;
  const unannounced = status.unannouncedCount;
  const unacknowledged = status.unacknowledgedCount;
  const deliveryWaiting =
    notice !== undefined && !noticeFailed(status) && notice.state !== DeliveryState.RUNNER_ADMITTED;
  return (
    <Paper withBorder p="md">
      <Stack gap="xs">
        <Group justify="space-between">
          <Text fw={600}>Session {sessionId}</Text>
        </Group>
        {!live && (
          <Text size="xs" c="dimmed">
            Disconnected; showing last snapshot
          </Text>
        )}
        {notice && (
          <Text size="sm">
            Latest notice through {notice.throughCursor.toString()}: {words(DeliveryState[notice.state] ?? "unknown")}
            {notice.reason && !noticeFailed(status) ? ` (${notice.reason})` : ""}
          </Text>
        )}
        {noticeFailed(status) && (
          <Text c="red" size="sm">
            Delivery: {notice?.reason ?? words(DeliveryState[notice?.state ?? 0] ?? "unknown")}
          </Text>
        )}
        {deliveryWaiting && requiredEnvironmentDeleted && (
          <Text size="sm">
            This Session&apos;s required Environment was deleted. Notifications remain in the inbox while delivery
            waits; a same-name replacement cannot receive this Session&apos;s notice.
          </Text>
        )}
        {ordered.length === 0 && unannounced > BigInt(0) && (
          <Text size="sm">{unannounced.toString()} awaiting notice</Text>
        )}
        {status.wait !== MailboxNoticeWait.NONE && status.wait !== MailboxNoticeWait.UNSPECIFIED && (
          <Text size="sm">
            Notice: {words(MailboxNoticeWait[status.wait] ?? "unknown")}
            {status.noticeDueAt ? ` · eligible ${time(status.noticeDueAt)}` : ""}
          </Text>
        )}
        <Divider label={`Entries after acknowledgement · ${unacknowledged.toString()} not acknowledged`} />
        {ordered.length === 0 && (
          <Text size="sm" c="dimmed">
            No unacknowledged entries
          </Text>
        )}
        {ordered.map((entry, index) => {
          const label = entryLabel(entry);
          return (
            <div key={entry.cursor.toString()}>
              {entry.cursor > covered && (index === 0 || ordered[index - 1].cursor <= covered) && (
                <Divider
                  label={`Notice covered through #${covered.toString()} · ${unannounced.toString()} awaiting notice below`}
                />
              )}
              <Group gap="xs" wrap="nowrap" align="flex-start" py={4}>
                <Text size="xs" c="dimmed">
                  #{entry.cursor.toString()}
                </Text>
                <Stack gap={0} style={{ flex: 1 }}>
                  <Text size="sm" style={{ overflowWrap: "anywhere" }}>
                    {label.title}
                  </Text>
                  {label.content !== "" && (
                    <Text
                      size="xs"
                      c="dimmed"
                      ff="monospace"
                      style={{ overflowWrap: "anywhere", whiteSpace: "pre-wrap" }}
                    >
                      {label.content}
                    </Text>
                  )}
                </Stack>
                <Text size="xs" c="dimmed">
                  {iso(entry.createdAt) ? clockTime(iso(entry.createdAt)!) : ""}
                </Text>
              </Group>
            </div>
          );
        })}
        {more && (
          <Text size="xs" c="dimmed">
            Showing the first {ENTRIES_SHOWN} entries after acknowledgement; more entries remain.
          </Text>
        )}
        <Divider label="Subscriptions" />
        {shown.length === 0 && shownDispatcher.length === 0 && <Text size="sm">No subscriptions to show</Text>}
        {shown.map((sub) => (
          <Stack gap={2} key={sub.id}>
            <Text size="sm">
              {sourceLabel(sub.source)} · {subscriptionLabel(sub)}
            </Text>
            <SourceHealth sub={sub} expiry={`Expires ${time(sub.expiresAt)}`} />
          </Stack>
        ))}
        {shownDispatcher.map(({ sub, state }) => {
          const health = providerStatus.get(sub.subscriptionId);
          return (
            <Stack gap={2} key={`dispatcher/${sub.subscriptionId}`}>
              <Text size="sm">
                {sourceLabel(sub.source)} · {state}
              </Text>
              <Text size="xs" c="dimmed">
                Dispatcher watch · {state === "expired" ? "expired" : "expires"} {time(sub.expiresAt)}
              </Text>
              {hasProviderStatus(state) &&
                providerItems !== null &&
                (health ? (
                  <SourceHealth sub={health} expiry={null} />
                ) : (
                  <Text size="xs" c="dimmed">
                    Provider has not picked this up yet
                  </Text>
                ))}
            </Stack>
          );
        })}
        <Accordion variant="contained" chevronPosition="right">
          <Accordion.Item value="diagnostics">
            <Accordion.Control>Inbox diagnostics</Accordion.Control>
            <Accordion.Panel>
              <Stack gap="xs">
                <Text size="xs" c="dimmed">
                  Inbox {mailbox?.mailboxId}
                </Text>
                <Text size="sm">
                  Cursors: latest {mailbox?.lastCursor.toString()} · notice-covered {covered.toString()} · acknowledged{" "}
                  {acknowledged.toString()}
                </Text>
                {status.noticeDueAt && (
                  <Text size="xs" c="dimmed">
                    Unannounced entries become due for a notice {time(status.noticeDueAt)}
                  </Text>
                )}
              </Stack>
            </Accordion.Panel>
          </Accordion.Item>
        </Accordion>
      </Stack>
    </Paper>
  );
}

export function NotificationStatus({
  sandbox,
  sessionIds,
  deletedEnvironmentSessionIds = [],
  opened,
  onClose,
}: {
  sandbox: string;
  sessionIds: readonly string[];
  deletedEnvironmentSessionIds?: readonly string[];
  opened: boolean;
  onClose: () => void;
}): JSX.Element {
  const [filter, setFilter] = useState<SubscriptionFilter>("not-cancelled");
  return (
    <Drawer opened={opened} onClose={onClose} title={`Notifications · ${sandbox}`} position="right" size="lg">
      <ScrollArea h="calc(100vh - 110px)">
        <Stack gap="md" pr="sm">
          <Text size="sm" c="dimmed">
            Read-only status. Runner confirmation does not mean the agent handled a notice.
          </Text>
          <Select
            label="Show subscriptions"
            value={filter}
            onChange={(value) => {
              if (
                value === "not-cancelled" ||
                value === "active" ||
                value === "expired" ||
                value === "cancelled" ||
                value === "all"
              )
                setFilter(value);
            }}
            data={[
              { value: "not-cancelled", label: "Not cancelled" },
              { value: "active", label: "Active" },
              { value: "expired", label: "Expired" },
              { value: "cancelled", label: "Cancelled" },
              { value: "all", label: "All" },
            ]}
            size="sm"
            w={200}
            allowDeselect={false}
          />
          {opened &&
            sessionIds.map((sessionId) => (
              <InboxDetails
                key={sessionId}
                sessionId={sessionId}
                filter={filter}
                requiredEnvironmentDeleted={deletedEnvironmentSessionIds.includes(sessionId)}
              />
            ))}
          {opened && sessionIds.length === 0 && <Text>No loaded Sessions.</Text>}
        </Stack>
      </ScrollArea>
    </Drawer>
  );
}
