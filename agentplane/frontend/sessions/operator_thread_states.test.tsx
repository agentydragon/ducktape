// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanupMounted } from "../../../util/frontend/testing/react";
import {
  WatchOperatorThreadStatesResponseSchema,
  type WatchOperatorThreadStatesResponse,
} from "../../app/api/app_service_pb";
import { mountWithTopbar } from "../testing/topbar";
import type * as ConnectModule from "../transport/connect";
import type { CollectionWatchHandlers } from "../transport/watch_collection";
import { OperatorThreadStatesProvider, useOperatorThreadStates } from "./operator_thread_states";

const watches = vi.hoisted(() => [] as CollectionWatchHandlers<WatchOperatorThreadStatesResponse>[]);
vi.mock("../transport/connect", async (importOriginal) => ({
  ...(await importOriginal<typeof ConnectModule>()),
  followConnect: (_open: unknown, handlers: CollectionWatchHandlers<WatchOperatorThreadStatesResponse>) => {
    watches.push(handlers);
    return () => {};
  },
}));
afterEach(cleanupMounted);

function Title() {
  const { rows, current } = useOperatorThreadStates();
  return (
    <output>
      {current ? "live" : "waiting"}:{rows?.get("demo")?.title}
    </output>
  );
}

it("shares a watch and keeps the last complete title through partial reconnects", async () => {
  const { container } = await mountWithTopbar(
    <OperatorThreadStatesProvider>
      <Title />
      <Title />
    </OperatorThreadStatesProvider>
  );
  expect(watches).toHaveLength(1);
  const watch = watches[0]!;
  const titles = () => Array.from(container.querySelectorAll("output"), (item) => item.textContent);
  const opening = (title: string) =>
    act(() => {
      watch.onOpen();
      watch.onConnection({ phase: "live", since: 0 });
      watch.onFrame(
        create(WatchOperatorThreadStatesResponseSchema, {
          frame: { case: "upsert", value: { threadId: "demo", title } },
        })
      );
    });
  const checkpoint = () =>
    act(() =>
      watch.onFrame(create(WatchOperatorThreadStatesResponseSchema, { frame: { case: "caughtUp", value: {} } }))
    );
  opening("Before");
  checkpoint();
  expect(titles()).toEqual(["live:Before", "live:Before"]);
  act(() => watch.onConnection({ phase: "reconnecting", since: 1, attempt: 1, lastError: "offline" }));
  opening("After");
  expect(titles()).toEqual(["waiting:Before", "waiting:Before"]);
  checkpoint();
  expect(titles()).toEqual(["live:After", "live:After"]);
});
