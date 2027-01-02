import { Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";

import {
  type Dispatch,
  type Mailbox,
  type MailboxEntry,
  type MailboxSubscription,
  type Session,
  SessionDispatcherService,
} from "../../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { rpcCall, rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import { DispatchDetails, SessionRecord, SessionSetup } from "../session_widgets";
import {
  batchGetDispatchesRead,
  getDispatchRead,
  getMailboxMessageRead,
  getMailboxStatusRead,
  getSessionRead,
  getSubscriptionRead,
  listSessionDispatchesRead,
  listSessionsRead,
  listSubscriptionsRead,
  readMailboxRead,
} from "../../reads/sessions";
import { EnvironmentLink, IdentityLink, SessionLink, ThreadLink } from "../../../references/links";
import { TextBlock } from "../../../ui/text_block";

function DispatchResult({ dispatch }: { dispatch: Dispatch | undefined }): ReactNode {
  return dispatch ? <DispatchDetails value={dispatch} /> : <Text size="sm">No command delivery returned.</Text>;
}

function SessionResult({ session, label }: { session: Session | undefined; label: string }): ReactNode {
  return session ? <SessionRecord session={session} label={label} /> : <Text size="sm">No Session returned.</Text>;
}

function MailboxCursors({ mailbox }: { mailbox: Mailbox | undefined }): ReactNode {
  if (!mailbox) return <Text size="sm">No inbox returned.</Text>;
  return (
    <Text size="sm">
      Acknowledged through entry {mailbox.acknowledged.toString()}; the newest is entry {mailbox.lastCursor.toString()}.
    </Text>
  );
}

function entryCount(count: bigint): string {
  return count === 1n ? "1 entry" : `${count} entries`;
}

// The providers that write mailbox events.
const eventNames: ReadonlyMap<string, string> = new Map([
  ["actions", "an Actions event"],
  ["dispatcher", "a Dispatcher notice"],
  ["github", "a GitHub event"],
  ["sessions", "a Session event"],
  ["threads", "a Threads event"],
]);

function MailboxEntryLine({ entry }: { entry: MailboxEntry }): ReactNode {
  const content = entry.content;
  const what =
    content.case === "event" ? (
      (eventNames.get(content.value.provider) ?? `an event from ${content.value.provider}`)
    ) : content.case === "message" ? (
      <>
        a message from{" "}
        {content.value.sender?.uid ? (
          <IdentityLink uid={content.value.sender.uid} recordedName={content.value.sender.name} />
        ) : content.value.senderEnvironmentUid ? (
          <EnvironmentLink
            uid={content.value.senderEnvironmentUid}
            recordedName={content.value.senderEnvironmentName}
          />
        ) : (
          content.value.sender?.name || content.value.senderEnvironmentName || "an unknown sender"
        )}
      </>
    ) : (
      "an entry this page cannot show"
    );
  return (
    <Text size="sm">
      Entry {entry.cursor.toString()} is {what}.
    </Text>
  );
}

type SubscriptionSource = NonNullable<NonNullable<MailboxSubscription["source"]>["provider"]["case"]>;

const sourceNames: Record<SubscriptionSource, string> = {
  actions: "Actions",
  github: "GitHub",
  threads: "Threads",
  session: "Session",
};

function SubscriptionLine({ subscription }: { subscription: MailboxSubscription }): ReactNode {
  const source = subscription.source?.provider.case;
  const state = subscription.cancelled
    ? "was cancelled"
    : subscription.accepted === false
      ? "was refused"
      : subscription.accepted
        ? "is active"
        : "waits for its provider to accept it";
  return (
    <Text size="sm">
      {source ? `${sourceNames[source]} subscription` : "Subscription"} {subscription.subscriptionId} {state}
      {subscription.source?.provider.case === "threads" && (
        <>
          {" "}
          for <ThreadLink uid={subscription.source.provider.value.threadId} />
        </>
      )}
      {subscription.source?.provider.case === "session" && (
        <>
          {" "}
          for <SessionLink id={subscription.source.provider.value.sessionId} />
        </>
      )}
      .
    </Text>
  );
}

const methods = SessionDispatcherService.method;

export const sessionsPresentationGroup: ReturnType<typeof rpcPresentationGroup> = rpcPresentationGroup(
  SessionDispatcherService,
  [
    rpcCall(methods.createSession, {
      label: "Create Session",
      args: ({ args }) => {
        const placement = args.spec?.placement?.kind;
        const environmentUid =
          placement?.case === "environmentHosted"
            ? placement.value.environmentUid
            : placement?.case === "centralSamplerV1"
              ? placement.value.executorEnvironmentUid
              : undefined;
        return (
          <Stack gap="xs">
            {args.identityUid && <IdentityLink uid={args.identityUid} size="sm" />}
            {environmentUid && <EnvironmentLink uid={environmentUid} size="sm" />}
            {placement?.case === "centralSamplerV1" && !environmentUid && <Text size="sm">No fixed Environment</Text>}
            {args.spec && <SessionSetup spec={args.spec} setupScript={args.setupScript} />}
          </Stack>
        );
      },
      result: ({ result }) => <SessionResult session={result.session} label="Session created" />,
    }),
    rpcRead(getSessionRead, {
      label: "Read Dispatcher Session",
      args: ({ args }) => <SessionLink id={args.sessionId} size="sm" />,
      result: ({ result }) => <SessionResult session={result.session} label="Dispatcher Session record" />,
    }),
    rpcRead(listSessionsRead, {
      label: "List Sessions",
      result: ({ result }) => (
        <Stack gap="sm">
          {result.sessions.length ? (
            result.sessions.map((item) => <SessionLink key={item.sessionId} id={item.sessionId} size="sm" />)
          ) : (
            <Text size="sm">No Session records are visible.</Text>
          )}
          {result.nextPageToken && (
            <Text size="sm" c="dimmed">
              More Sessions available.
            </Text>
          )}
        </Stack>
      ),
    }),
    rpcRead(getDispatchRead, {
      label: "Read command delivery",
      result: ({ result }) => (
        <Stack gap={4}>
          {result.dispatch && <Text size="sm">Command {result.dispatch.commandId.slice(0, 8)}</Text>}
          <DispatchResult dispatch={result.dispatch} />
        </Stack>
      ),
    }),
    rpcRead(batchGetDispatchesRead, {
      label: "Read selected command deliveries",
      args: ({ args }) => (
        <Text size="sm">
          {args.commandIds.length === 1 ? "One selected command" : `${args.commandIds.length} selected commands`} for{" "}
          <SessionLink id={args.sessionId} />.
        </Text>
      ),
      result: ({ result }) => (
        <Stack gap="xs">
          {result.results.map(({ commandId, result: entry }) => (
            <Stack gap={4} key={commandId}>
              <Text size="sm">Command {commandId.slice(0, 8)}</Text>
              <DispatchResult dispatch={entry.case === "dispatch" ? entry.value : undefined} />
            </Stack>
          ))}
        </Stack>
      ),
    }),
    rpcRead(listSessionDispatchesRead, {
      label: "List command deliveries",
      args: ({ args }) => (
        <Text size="sm">
          Retained deliveries for <SessionLink id={args.sessionId} />.
        </Text>
      ),
      result: ({ result }) => (
        <Stack gap="xs">
          {result.dispatches.map((dispatch) => (
            <Stack gap={4} key={dispatch.commandId}>
              <Text size="sm">Command {dispatch.commandId.slice(0, 8)}</Text>
              <DispatchResult dispatch={dispatch} />
            </Stack>
          ))}
          {result.dispatches.length === 0 && <Text size="sm">No retained command deliveries.</Text>}
          {result.nextPageToken && (
            <Text size="sm" c="dimmed">
              More deliveries available.
            </Text>
          )}
        </Stack>
      ),
    }),
    rpcRead(readMailboxRead, {
      label: "Read Session inbox",
      args: ({ args }) => (
        <Text size="sm">
          Entries in the inbox of <SessionLink id={args.sessionId} />, without acknowledging them.
        </Text>
      ),
      result: ({ result }) => (
        <Stack gap={4}>
          <MailboxCursors mailbox={result.mailbox} />
          {result.entries.length ? (
            result.entries.map((entry) => <MailboxEntryLine key={entry.cursor.toString()} entry={entry} />)
          ) : (
            <Text size="sm">No entries.</Text>
          )}
        </Stack>
      ),
    }),
    rpcRead(getMailboxStatusRead, {
      label: "Check Session inbox",
      args: ({ args }) => (
        <Text size="sm">
          The inbox status of <SessionLink id={args.sessionId} />.
        </Text>
      ),
      result: ({ result }) => (
        <Stack gap={4}>
          <MailboxCursors mailbox={result.status?.mailbox} />
          {result.status && (
            <Text size="sm">
              {entryCount(result.status.unacknowledgedCount)} awaiting acknowledgement,{" "}
              {entryCount(result.status.unannouncedCount)} not yet announced.
            </Text>
          )}
        </Stack>
      ),
    }),
    rpcRead(getMailboxMessageRead, {
      label: "Check sent message",
      result: ({ result }) =>
        result.message ? (
          <Text size="sm">
            <SessionLink id={result.message.sessionId} />{" "}
            {result.message.acknowledged
              ? "has acknowledged it."
              : result.message.covered
                ? "was told about it and has not acknowledged it yet."
                : "has not been told about it yet."}
          </Text>
        ) : (
          <Text size="sm">No message returned.</Text>
        ),
    }),
    rpcCall(methods.acknowledgeMailbox, {
      label: "Acknowledge Session inbox",
      args: ({ args }) => (
        <Text size="sm">
          Acknowledges the inbox of <SessionLink id={args.sessionId} /> through entry {args.throughCursor.toString()}.
        </Text>
      ),
      result: ({ result }) => <MailboxCursors mailbox={result.mailbox} />,
    }),
    rpcRead(getSubscriptionRead, {
      label: "Inspect Session subscription",
      args: ({ args }) => (
        <Text size="sm">
          Subscription {args.subscriptionId} of <SessionLink id={args.sessionId} />.
        </Text>
      ),
      result: ({ result }) =>
        result.subscription ? (
          <SubscriptionLine subscription={result.subscription} />
        ) : (
          <Text size="sm">No subscription returned.</Text>
        ),
    }),
    rpcRead(listSubscriptionsRead, {
      label: "List Session subscriptions",
      args: ({ args }) => (
        <Text size="sm">
          The subscriptions of <SessionLink id={args.sessionId} />.
        </Text>
      ),
      result: ({ result }) => (
        <Stack gap={4}>
          {result.subscriptions.length ? (
            result.subscriptions.map((item) => <SubscriptionLine key={item.subscriptionId} subscription={item} />)
          ) : (
            <Text size="sm">No subscriptions.</Text>
          )}
        </Stack>
      ),
    }),
    rpcCall(methods.submitInput, {
      label: "Submit Session input",
      args: ({ args }) => (
        <Stack gap="xs">
          <SessionLink id={args.sessionId} size="sm" />
          <TextBlock heading="Message" format="prose" text={args.text} />
        </Stack>
      ),
      result: ({ result }) => <DispatchResult dispatch={result.dispatch} />,
    }),
    rpcCall(methods.cancelDispatch, {
      label: "Cancel queued Session command",
      args: ({ args }) => <Text size="sm">Command {args.commandId}</Text>,
      result: ({ result }) => <DispatchResult dispatch={result.dispatch} />,
    }),
    rpcCall(methods.interruptTurn, {
      label: "Interrupt Session turn",
      args: ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.sessionId} size="sm" />
          <Text size="sm">Observed turn {args.turnId}</Text>
        </Stack>
      ),
      result: ({ result }) => <DispatchResult dispatch={result.dispatch} />,
    }),
    rpcCall(methods.changeModel, {
      label: "Change Session model",
      args: ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.sessionId} size="sm" />
          <Text size="sm">Use {args.model} for future turns</Text>
        </Stack>
      ),
      result: ({ result }) => <DispatchResult dispatch={result.dispatch} />,
    }),
    rpcCall(methods.changeReasoningEffort, {
      label: "Change Session reasoning effort",
      args: ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.sessionId} size="sm" />
          <Text size="sm">Set reasoning effort to {args.effort} for future turns</Text>
        </Stack>
      ),
      result: ({ result }) => <DispatchResult dispatch={result.dispatch} />,
    }),
  ]
);
