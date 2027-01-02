import { Stack, Text } from "@mantine/core";
import { ActionService, ActionState } from "../../../action_service/api/action_service_pb";
import { ActionRequestLink, IdentityLink } from "../../references/links";
import { nativeRead } from "../rpc";
import { rpcPresentationGroup, rpcRead } from "./session_action_presentation";

const methods = ActionService.method;

export const actionAuditPresentationGroup: ReturnType<typeof rpcPresentationGroup> = rpcPresentationGroup(
  ActionService,
  [
    rpcRead(
      nativeRead(methods.getActionPolicy, { identityUid: true }, () => "Auto-approval rules for the acting Identity"),
      {
        label: "Read Action policy",
        args: ({ args }) => (
          <Text size="sm">
            Auto-approval rules for {args.identityUid ? <IdentityLink uid={args.identityUid} /> : "the acting Identity"}
            .
          </Text>
        ),
        result: ({ result }) => {
          const policy = result.actionPolicy;
          if (!policy) return <Text size="sm">No Action policy returned.</Text>;
          return (
            <Text size="sm">
              {policy.synced ? `${policy.autoApproveIf.length} auto-approval rules.` : "Action policy is not synced."}
            </Text>
          );
        },
      }
    ),
    rpcRead(
      nativeRead(
        methods.listActionRequestEvents,
        { requestId: true, afterSequence: true, limit: true },
        ({ requestId }) => `Retained state changes of request ${requestId}`
      ),
      {
        label: "Read Action request events",
        args: ({ args }) => (
          <Text size="sm">
            Retained state changes of <ActionRequestLink uid={args.requestId} />.
          </Text>
        ),
        result: ({ result }) => (
          <Stack gap={4}>
            {result.events.map((event) => (
              <Text key={event.sequence.toString()} size="sm">
                {ActionState[event.state]}
              </Text>
            ))}
            {result.events.length === 0 && <Text size="sm">No state changes returned.</Text>}
          </Stack>
        ),
      }
    ),
    rpcRead(
      nativeRead(
        methods.queryActionRequests,
        {
          states: true,
          group: true,
          name: true,
          createdSince: true,
          createdBefore: true,
          limit: true,
          page: true,
          callerIdentityUids: true,
          idempotencyKey: true,
          fieldMask: true,
          order: true,
          excludePolicyAllowed: true,
        },
        () => "Visible Action requests"
      ),
      {
        label: "Find Action requests",
        args: ({ args }) => (
          <Stack gap={4}>
            <Text size="sm">
              {args.group
                ? `Requests for ${args.name ? `${args.group}/${args.name}` : `the ${args.group} group`}`
                : "Visible Action requests"}
            </Text>
            {args.callerIdentityUids.map((uid, index) => (
              <IdentityLink key={`${uid}:${index}`} uid={uid} size="sm" />
            ))}
          </Stack>
        ),
        result: ({ result }) => (
          <Stack gap={4}>
            {result.actionRequests.map((request) => (
              <Text key={request.id} size="sm">
                <ActionRequestLink uid={request.id} recordedName={request.title} /> · {ActionState[request.state]}
              </Text>
            ))}
            {result.actionRequests.length === 0 && <Text size="sm">No matching requests.</Text>}
            {result.nextCursor && (
              <Text size="sm" c="dimmed">
                More requests available.
              </Text>
            )}
          </Stack>
        ),
      }
    ),
  ]
);
