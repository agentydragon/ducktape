import { ThreadService } from "../../../thread_service/api/threads_pb";
import { referenceText } from "../../references/names";
import { rpcEntry } from "../rpc";
import { rpcNotification } from "./common";
import type { ActionNotificationFormatter } from "./types";

export const threadReadsNotification: [string, ReadonlyMap<string, ActionNotificationFormatter>] = rpcEntry(
  ThreadService,
  new Map([
    rpcNotification(ThreadService.method.listThreads, ({ includeClosed }) =>
      includeClosed ? "List Threads, including closed Threads" : "List open Threads"
    ),
    rpcNotification(
      ThreadService.method.readThread,
      async ({ threadId }, records) =>
        `Read messages of ${referenceText("Thread", threadId, await records.threadTitle(threadId))}`
    ),
    rpcNotification(
      ThreadService.method.readThreadMessage,
      async ({ threadId, messageId }, records) =>
        `Read message ${messageId} in ${referenceText("Thread", threadId, await records.threadTitle(threadId))}`
    ),
  ])
);
