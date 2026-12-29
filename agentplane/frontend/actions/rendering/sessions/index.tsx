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
import type { ActionPresentation } from "../presentation";
import {
  getDispatchRead,
  getMailboxMessageRead,
  getMailboxStatusRead,
  getSessionRead,
  getSubscriptionRead,
  listSessionsRead,
  listSubscriptionsRead,
  readMailboxRead,
} from "../../schemas/session_reads";
import { EnvironmentLink, IdentityLink, SessionLink } from "../../../references/links";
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
      Acknowledged through {mailbox.acknowledged.toString()} of {mailbox.lastCursor.toString()}
    </Text>
  );
}

function MailboxEntryLine({ entry }: { entry: MailboxEntry }): ReactNode {
  const content = entry.content;
  const what =
    content.case === "event"
      ? `${content.value.provider} event`
      : content.case === "message"
        ? `Message from ${content.value.sender?.name || content.value.senderEnvironmentName || "unknown sender"}`
        : "Unknown entry";
  return (
    <Text size="sm">
      #{entry.cursor.toString()} · {what}
    </Text>
  );
}

const sourceLabels: ReadonlyMap<string, string> = new Map([
  ["actions", "Actions"],
  ["github", "GitHub"],
  ["threads", "Threads"],
  ["session", "Session"],
]);

function SubscriptionLine({ subscription }: { subscription: MailboxSubscription }): ReactNode {
  const provider = subscription.source?.provider.case;
  const state = subscription.cancelled
    ? "cancelled"
    : subscription.accepted === false
      ? "refused"
      : subscription.accepted
        ? "accepted"
        : "pending";
  return (
    <Text size="sm">
      {sourceLabels.get(provider ?? "") ?? "Unknown"} subscription {subscription.subscriptionId} · {state}
    </Text>
  );
}

const methods = SessionDispatcherService.method;

export const sessionsPresentationGroup: readonly [string, ReadonlyMap<string, ActionPresentation>] =
  rpcPresentationGroup(SessionDispatcherService, [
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
            {args.identity && <IdentityLink uid={args.identity.uid} recordedName={args.identity.name} size="sm" />}
            {environmentUid && <EnvironmentLink uid={environmentUid} size="sm" />}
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
      args: ({ args }) => (
        <Text size="sm">
          {args.limit ? `Up to ${args.limit} Sessions` : "A page of Sessions"}
          {args.pageToken ? " · next page" : ""}
        </Text>
      ),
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
      args: ({ args }) => <Text size="sm">Command {args.commandId}</Text>,
      result: ({ result }) => (
        <Stack gap={4}>
          {result.dispatch && <Text size="sm">Command {result.dispatch.commandId.slice(0, 8)}</Text>}
          <DispatchResult dispatch={result.dispatch} />
        </Stack>
      ),
    }),
    rpcRead(readMailboxRead, {
      label: "Read Session inbox",
      args: ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.sessionId} size="sm" />
          <Text size="sm">
            Up to {args.limit || 50} entries after cursor {args.afterCursor.toString()}, without acknowledging
          </Text>
        </Stack>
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
      args: ({ args }) => <SessionLink id={args.sessionId} size="sm" />,
      result: ({ result }) => (
        <Stack gap={4}>
          <MailboxCursors mailbox={result.status?.mailbox} />
          {result.status && (
            <Text size="sm">
              {result.status.unacknowledgedCount.toString()} unacknowledged ·{" "}
              {result.status.unannouncedCount.toString()} not yet announced
            </Text>
          )}
        </Stack>
      ),
    }),
    rpcRead(getMailboxMessageRead, {
      label: "Check sent message",
      args: ({ args }) => <Text size="sm">Message {args.messageId}</Text>,
      result: ({ result }) =>
        result.message ? (
          <Stack gap={4}>
            <SessionLink id={result.message.sessionId} size="sm" />
            <Text size="sm">
              {result.message.acknowledged
                ? "Acknowledged"
                : result.message.covered
                  ? "Announced"
                  : "Not yet announced"}
            </Text>
          </Stack>
        ) : (
          <Text size="sm">No message returned.</Text>
        ),
    }),
    rpcCall(methods.acknowledgeMailbox, {
      label: "Acknowledge Session inbox",
      args: ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.sessionId} size="sm" />
          <Text size="sm">Through cursor {args.throughCursor.toString()}</Text>
        </Stack>
      ),
      result: ({ result }) => <MailboxCursors mailbox={result.mailbox} />,
    }),
    rpcRead(getSubscriptionRead, {
      label: "Inspect Session subscription",
      args: ({ args }) => (
        <Stack gap={4}>
          <SessionLink id={args.sessionId} size="sm" />
          <Text size="sm">Subscription {args.subscriptionId}</Text>
        </Stack>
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
        <Stack gap={4}>
          <SessionLink id={args.sessionId} size="sm" />
          {args.afterVersion > 0n && <Text size="sm">After version {args.afterVersion.toString()}</Text>}
        </Stack>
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
  ]);
