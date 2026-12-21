// @vitest-environment happy-dom
import { expect, it } from "vitest";
import { liveRpcWatch, publishStreams } from "./network";

it("publishes deltas only to matching live watches and removes canceled readers", async () => {
  const updates: string[] = [];
  const response = liveRpcWatch(
    "WatchActionRequests",
    [{ snapshotComplete: {} }],
    () => {
      updates.push("published");
      return [{ upsert: { id: "changed" } }];
    },
    undefined
  );
  const reader = response.frames.getReader();
  expect((await reader.read()).value).toEqual({ snapshotComplete: {} });
  publishStreams("WatchOther");
  expect(updates).toEqual([]);
  publishStreams("WatchActionRequests");
  expect((await reader.read()).value).toEqual({ upsert: { id: "changed" } });
  expect(updates).toEqual(["published"]);
  await reader.cancel();
  publishStreams("WatchActionRequests");
  expect(updates).toEqual(["published"]);
});

it("removes an aborted watch and honors a signal already aborted at construction", async () => {
  for (const alreadyAborted of [false, true]) {
    const stopped = new AbortController();
    let published = false;
    if (alreadyAborted) stopped.abort();
    const response = liveRpcWatch(
      "/WatchAbort",
      [],
      () => {
        published = true;
        return [];
      },
      stopped.signal
    );
    const reader = response.frames.getReader();
    if (!alreadyAborted) stopped.abort();
    await expect(reader.read()).rejects.toThrow("aborted");
    publishStreams("WatchAbort");
    expect(published).toBe(false);
  }
});
