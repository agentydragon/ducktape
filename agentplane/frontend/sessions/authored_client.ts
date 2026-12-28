import { type Client } from "@connectrpc/connect";
import { binaryClient } from "../transport/connect";
import { ThreadService, type Message, type ReadThreadResponse } from "../../thread_service/api/threads_pb";

export const threads: Client<typeof ThreadService> = binaryClient(ThreadService, "/upstream/threads");

export function readThread(
  threadId: string,
  before?: bigint,
  limit = 50,
  signal?: AbortSignal
): Promise<ReadThreadResponse> {
  return threads.readThread(
    {
      threadId,
      limit,
      cursor: before === undefined ? undefined : { case: "beforePosition", value: before },
    },
    { signal }
  );
}
export async function revision(threadId: string, m: Message, revision: bigint): Promise<Message | undefined> {
  return (await threads.readThreadMessage({ threadId, messageId: m.messageId, revision })).message;
}
export async function publish(
  threadId: string,
  idempotencyKey: string,
  body: string,
  edit: Message | null
): Promise<void> {
  if (edit) {
    await threads.editThreadMessage({
      threadId,
      messageId: edit.messageId,
      idempotencyKey,
      body,
      expectedRevision: edit.revision,
    });
  } else {
    await threads.postThreadMessage({ threadId, idempotencyKey, body });
  }
}
