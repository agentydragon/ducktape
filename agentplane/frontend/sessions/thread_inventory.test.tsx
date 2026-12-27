// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted } from "../../../util/frontend/testing/react";
import { WatchThreadsResponseSchema, type WatchThreadsResponse } from "../../thread_service/api/threads_pb";
import { mountWithTopbar } from "../testing/topbar";
import type * as ConnectModule from "../transport/connect";
import type { CollectionWatchHandlers } from "../transport/watch_collection";
import { ThreadInventoryProvider, useThreadInventory } from "./thread_inventory";

const watches = vi.hoisted(() => [] as CollectionWatchHandlers<WatchThreadsResponse>[]);
vi.mock("../transport/connect", async (importOriginal) => ({
  ...(await importOriginal<typeof ConnectModule>()),
  followConnect: (_open: unknown, handlers: CollectionWatchHandlers<WatchThreadsResponse>) => {
    watches.push(handlers);
    return () => {};
  },
}));
afterEach(cleanupMounted);

function List() {
  const inventory = useThreadInventory();
  return (
    <>
      <output>{inventory?.items?.map((t) => t.threadId).join(",")}</output>
      {inventory?.more && <button onClick={inventory.expand}>More</button>}
    </>
  );
}

it("retains complete windows during expansion and reconnect, including an offline edit", async () => {
  const { container } = await mountWithTopbar(
    <ThreadInventoryProvider>
      <List />
      <List />
    </ThreadInventoryProvider>
  );
  const lists = () => Array.from(container.querySelectorAll("output"), (node) => node.textContent);
  const open = () => {
    const watch = watches.at(-1)!;
    act(() => {
      watch.onOpen();
      watch.onConnection({ phase: "live", since: 0 });
    });
    return {
      upsert: (threadId: string, nanos: number) =>
        act(() =>
          watch.onFrame(
            create(WatchThreadsResponseSchema, {
              frame: { case: "upsert", value: { threadId, lastActivityAt: { seconds: 1n, nanos } } },
            })
          )
        ),
      done: () =>
        act(() => watch.onFrame(create(WatchThreadsResponseSchema, { frame: { case: "caughtUp", value: {} } }))),
    };
  };
  const first = open();
  for (let i = 0; i <= 10; i++) first.upsert(String(i), 10 - i);
  first.done();
  const initial = "0,1,2,3,4,5,6,7,8,9";
  expect(lists()).toEqual([initial, initial]);
  act(() => container.querySelector("button")!.click());
  expect(watches).toHaveLength(2);
  const expanded = open();
  expanded.upsert("a", 1);
  expect(lists()).toEqual([initial, initial]);
  expanded.upsert("b", 2);
  expanded.done();
  expect(lists()).toEqual(["b,a", "b,a"]);
  act(() => watches[1]!.onConnection({ phase: "reconnecting", since: 1, attempt: 1, lastError: "offline" }));
  const reconnected = open();
  reconnected.upsert("a", 3);
  expect(lists()).toEqual(["b,a", "b,a"]);
  reconnected.upsert("b", 2);
  reconnected.done();
  expect(lists()).toEqual(["a,b", "a,b"]);
});
