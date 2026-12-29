import { Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";

import {
  type Dispatch,
  type Session,
  SessionDispatcherService,
} from "../../../../controlplane/session_dispatcher/api/session_dispatcher_pb";
import { rpcCall, rpcPresentationGroup, rpcRead } from "../session_action_presentation";
import { DispatchDetails, SessionRecord, SessionSetup } from "../session_widgets";
import type { ActionPresentation } from "../presentation";
import { getDispatchRead, getSessionRead, listSessionsRead } from "../../schemas/session_reads";
import { EnvironmentLink, IdentityLink, SessionLink } from "../../../references/links";
import { TextBlock } from "../../../ui/text_block";

function DispatchResult({ dispatch }: { dispatch: Dispatch | undefined }): ReactNode {
  return dispatch ? <DispatchDetails value={dispatch} /> : <Text size="sm">No command delivery returned.</Text>;
}

function SessionResult({ session, label }: { session: Session | undefined; label: string }): ReactNode {
  return session ? <SessionRecord session={session} label={label} /> : <Text size="sm">No Session returned.</Text>;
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
            {args.identity && (
              <Text size="sm">
                <IdentityLink uid={args.identity.uid} recordedName={args.identity.name} />
              </Text>
            )}
            {environmentUid && (
              <Text size="sm">
                <EnvironmentLink uid={environmentUid} />
              </Text>
            )}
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
