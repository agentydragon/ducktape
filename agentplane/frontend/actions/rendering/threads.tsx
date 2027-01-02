import { Stack, Text } from "@mantine/core";
import { ThreadService } from "../../../thread_service/api/threads_pb";
import { IdentityLink, ThreadLink } from "../../references/links";
import { nativeRead } from "../rpc";
import { rpcPresentationGroup, rpcRead } from "./session_action_presentation";

const methods = ThreadService.method;

export const threadsPresentationGroup: ReturnType<typeof rpcPresentationGroup> = rpcPresentationGroup(ThreadService, [
  rpcRead(
    nativeRead(methods.listThreads, { afterThreadId: true, limit: true, includeClosed: true }, ({ includeClosed }) =>
      includeClosed ? "Visible Threads, including closed Threads" : "Open Threads visible to the acting Identity"
    ),
    {
      label: "List Threads",
      result: ({ result }) => (
        <Stack gap={4}>
          {result.threads.map((thread) => (
            <Text key={thread.threadId} size="sm">
              <ThreadLink uid={thread.threadId} />
              {thread.agent && (
                <>
                  {" "}
                  with <IdentityLink uid={thread.agent.uid} recordedName={thread.agent.name} />
                </>
              )}
            </Text>
          ))}
          {result.threads.length === 0 && <Text size="sm">No Threads returned.</Text>}
        </Stack>
      ),
    }
  ),
  rpcRead(
    nativeRead(
      methods.readThread,
      { threadId: true, limit: true, cursor: true },
      ({ threadId }) => `Messages of Thread ${threadId}`
    ),
    {
      label: "Read Thread messages",
      args: ({ args }) => (
        <Text size="sm">
          Messages of <ThreadLink uid={args.threadId} />.
        </Text>
      ),
      result: ({ result }) => (
        <Text size="sm">
          Returned {result.messages.length === 1 ? "one message" : `${result.messages.length} messages`}.
        </Text>
      ),
    }
  ),
  rpcRead(
    nativeRead(
      methods.readThreadMessage,
      { threadId: true, messageId: true, revision: true },
      ({ threadId, messageId }) => `Message ${messageId} in Thread ${threadId}`
    ),
    {
      label: "Read one Thread message",
      args: ({ args }) => (
        <Text size="sm">
          Message {args.messageId} in <ThreadLink uid={args.threadId} />.
        </Text>
      ),
      result: ({ result }) =>
        result.message ? (
          <Text size="sm">Returned revision {result.message.revision.toString()}.</Text>
        ) : (
          <Text size="sm">No message returned.</Text>
        ),
    }
  ),
]);
