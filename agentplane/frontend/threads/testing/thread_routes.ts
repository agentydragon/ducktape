/** Mock Thread Service and the operator's own Thread state. */
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { AppService, WatchOperatorThreadStatesResponseSchema } from "../../../app/api/app_service_pb";
import { ThreadService } from "../../../thread_service/api/threads_pb";
import { rpcRoute, type Route } from "../../testing/fetch_mock";
import { liveRpcWatch, publishStreams } from "../../testing/network";
import { SceneFlags } from "../../testing/scene_flags";

export const threadFlags: SceneFlags<"manyThreads" | "readPositionOutage" | "readPositionDenied"> = new SceneFlags();

function fail(code: Code, message: string): never {
  throw new ConnectError(message, code);
}

let postGate: Promise<void> | undefined;
let releasePost: (() => void) | undefined;
export const postKeys: string[] = [];
let otherReply: string | undefined;
let threadTitle = "";
let seenChange = 0n;
const lifecycleVersions = new Map<string, bigint>();
const authoredMetadata = (threadId: string) => ({
  lifecycleVersion: lifecycleVersions.get(threadId) ?? 0n,
  closedAt: (lifecycleVersions.get(threadId) ?? 0n) % 2n ? { seconds: 1738368004n } : undefined,
  threadId,
  agent: { name: "public-coder", uid: "demo-coder" },
  lastChange: 3n + BigInt(postedMessages.length),
  lastActivityAt: { seconds: 1738368002n },
});
const postedMessages: { messageId: string; position: bigint; revision: bigint; body: string }[] = [];

export function seedReadThread(): void {
  seenChange = authoredMetadata("demo").lastChange;
}
/** Whether the page has marked everything in the demo Thread read. */
export function threadIsRead(): boolean {
  return seenChange >= authoredMetadata("demo").lastChange;
}
export function otherThreadReply(body: string): void {
  otherReply = body;
  publishStreams(ThreadService.method.watchThreads);
}
export function holdPosts(hold: boolean): void {
  if (hold)
    postGate = new Promise<void>((resolve) => {
      releasePost = resolve;
    });
  else releasePost?.();
}

let readMarkGate: Promise<void> | undefined;
let releaseReadMarks: (() => void) | undefined;
export function holdReadMarks(hold: boolean): void {
  if (hold)
    readMarkGate = new Promise<void>((resolve) => {
      releaseReadMarks = resolve;
    });
  else releaseReadMarks?.();
}

export const threadRoutes: Route[] = [
  rpcRoute(AppService.method.watchOperatorThreadStates, (_, signal) => {
    const frames = () => [
      create(WatchOperatorThreadStatesResponseSchema, {
        frame: { case: "upsert", value: { threadId: "demo", seenChange, title: threadTitle } },
      }),
      create(WatchOperatorThreadStatesResponseSchema, { frame: { case: "caughtUp", value: {} } }),
    ];
    return liveRpcWatch(AppService.method.watchOperatorThreadStates, frames(), frames, signal);
  }),
  rpcRoute(AppService.method.markThreadSeen, async ({ seenChange: change }) => {
    await readMarkGate;
    if (threadFlags.has("readPositionOutage")) fail(Code.Unavailable, "Read position temporarily unavailable");
    if (threadFlags.has("readPositionDenied")) fail(Code.PermissionDenied, "Read position denied");
    if (change > seenChange) seenChange = change;
    publishStreams(AppService.method.watchOperatorThreadStates);
    return {};
  }),
  rpcRoute(AppService.method.setThreadTitle, ({ title }) => {
    threadTitle = title;
    publishStreams(AppService.method.watchOperatorThreadStates);
    return {};
  }),
  rpcRoute(ThreadService.method.setThreadClosed, ({ threadId, closed, expectedLifecycleVersion }) => {
    const version = lifecycleVersions.get(threadId) ?? 0n;
    if (version !== expectedLifecycleVersion || closed === !!authoredMetadata(threadId).closedAt)
      return fail(Code.Aborted, "Thread state changed");
    lifecycleVersions.set(threadId, version + 1n);
    publishStreams(ThreadService.method.watchThread);
    publishStreams(ThreadService.method.watchThreads);
    return {};
  }),
  rpcRoute(ThreadService.method.watchThreads, ({ limit, includeClosed }, signal) => {
    if (threadFlags.has("manyThreads")) {
      const frames = () => [
        ...Array.from({ length: Math.min(45, limit) }, (_, i) => ({
          frame: {
            case: "upsert" as const,
            value: {
              threadId: `discussion-${i}`,
              agent: { name: `discussion-${i}` },
              lastActivityAt: { seconds: BigInt(1700000000 - i) },
              lastChange: 1n,
            },
          },
        })),
        create(ThreadService.method.watchThreads.output, { frame: { case: "caughtUp", value: {} } }),
      ];
      return liveRpcWatch(ThreadService.method.watchThreads, frames(), frames, signal);
    }
    const frames = () => [
      !includeClosed && authoredMetadata("demo").closedAt
        ? { frame: { case: "removed" as const, value: "demo" } }
        : { frame: { case: "upsert" as const, value: authoredMetadata("demo") } },
      ...(otherReply === undefined
        ? [
            {
              frame: {
                case: "upsert" as const,
                value: { threadId: "past", agent: { name: "previous", uid: "demo-coder" } },
              },
            },
            { frame: { case: "upsert" as const, value: { threadId: "standalone" } } },
          ]
        : [
            {
              frame: {
                case: "upsert" as const,
                value: {
                  threadId: "other",
                  agent: { name: "reviewer", uid: "demo-reviewer" },
                  lastActivityAt: { seconds: otherReply ? 1738368003n : 1738368001n },
                  lastChange: otherReply ? 1n : 0n,
                },
              },
            },
          ]),
      create(ThreadService.method.watchThreads.output, { frame: { case: "caughtUp", value: {} } }),
    ];
    return liveRpcWatch(ThreadService.method.watchThreads, frames(), frames, signal);
  }),
  rpcRoute(ThreadService.method.readThread, ({ threadId }) => ({
    thread: authoredMetadata(threadId),
    messages:
      threadId === "other"
        ? [{ messageId: "reply", position: 1n, revision: 1n, body: otherReply ?? "" }]
        : [
            ...postedMessages,
            {
              messageId: "second",
              position: 2n,
              revision: 1n,
              agent: { name: "public-coder" },
              body: "The spike starts at the **database restart**. I’m checking the writers.",
            },
            { messageId: "first", position: 1n, revision: 2n, body: "Compare the last **two days** of WAL growth." },
          ],
  })),
  rpcRoute(ThreadService.method.watchThread, ({ threadId }, signal) => {
    const checkpoint = () => ({ thread: authoredMetadata(threadId) });
    return liveRpcWatch(
      ThreadService.method.watchThread,
      [checkpoint()],
      () => (postedMessages[0] ? [{ message: postedMessages[0] }, checkpoint()] : [checkpoint()]),
      signal
    );
  }),
  rpcRoute(ThreadService.method.postThreadMessage, async (input) => {
    postKeys.push(input.idempotencyKey);
    if (!navigator.onLine) return fail(Code.Unavailable, "Could not post message");
    await postGate;
    const text = input.body;
    const position = String(postedMessages.length + 3);
    const message = { messageId: position, position: BigInt(position), revision: 1n, body: text };
    postedMessages.unshift(message);
    publishStreams(ThreadService.method.watchThread);
    publishStreams(ThreadService.method.watchThreads);
    return { message };
  }),
  rpcRoute(ThreadService.method.readThreadMessage, () => ({
    message: { messageId: "first", revision: 1n, body: "Compare the last day of WAL growth." },
  })),
];
