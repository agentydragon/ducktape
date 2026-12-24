// @vitest-environment happy-dom
import { MantineProvider } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { stubRpcWatchFetch } from "../testing/rpc_watch";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { EgressAdmin, Decision_Outcome } from "../../../egress/api/admin/egress_admin_pb";
import { EgressLog } from "./egress";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const FIRST = {
  eventId: "first-id",
  at: timestampFromDate(new Date("2026-09-02T10:00:01Z")),
  method: "GET",
  host: "first.example",
  port: 443,
  outcome: Decision_Outcome.ALLOW,
};
const LATE = {
  eventId: "second-id",
  at: timestampFromDate(new Date("2026-09-02T09:00:00Z")),
  method: "GET",
  host: "late.example",
  port: 443,
  outcome: Decision_Outcome.DENY,
};

function mount() {
  const { served } = stubRpcWatchFetch(EgressAdmin.method.watchDecisions);
  const container = document.createElement("div");
  const root = createRoot(container);
  const render = (uid: string) =>
    root.render(
      <MantineProvider>
        <MemoryRouter>
          <EgressLog key={uid} identity={{ name: "agent", uid }} />
        </MemoryRouter>
      </MantineProvider>
    );
  return { served, container, root, render };
}

it("reads exact Identity windows, clears on disconnect, and cancels for a same-name successor", async () => {
  vi.useFakeTimers();
  const { served, container, root, render } = mount();
  await act(async () => render("first"));
  expect(served[0]!.request.filter?.scope).toEqual({ case: "identityUid", value: "first" });
  expect(container.textContent).toContain("across all Sandboxes using this incarnation");
  await act(async () => {
    served[0]?.send({ frame: { case: "upsert", value: FIRST } });
    served[0]?.send({ frame: { case: "caughtUp", value: {} } });
  });
  expect(container.textContent).toContain("first.example");
  await act(async () => {
    served[0]?.send({ frame: { case: "removed", value: { eventId: "first-id" } } });
    served[0]?.send({ frame: { case: "upsert", value: LATE } });
    served[0]?.send({ frame: { case: "caughtUp", value: {} } });
  });
  expect(container.textContent).not.toContain("first.example");
  expect(container.textContent).toContain("late.example");
  await act(async () => served[0]?.drop());
  expect(container.textContent).not.toContain("late.example");
  expect(container.textContent).toContain("unavailable");
  await act(async () => render("second"));
  expect(served[0]?.signal?.aborted).toBe(true);
  expect(served[1]!.request.filter?.scope).toEqual({ case: "identityUid", value: "second" });
  await act(async () => served[1]?.send({ frame: { case: "caughtUp", value: {} } }));
  expect(container.textContent).toContain("No decisions yet.");
  await act(async () => root.unmount());
});

// CLEANUP(added 2026-12-24): Remove once Egress sends only upsert, removed and caught_up.
it("reads the earlier snapshot and delta frames", async () => {
  const { served, container, root, render } = mount();
  await act(async () => render("first"));
  await act(async () => served[0]?.send({ frame: { case: "snapshot", value: { decisions: [FIRST] } } }));
  expect(container.textContent).toContain("first.example");
  await act(async () => {
    served[0]?.send({ frame: { case: "delta", value: { removedEventIds: ["first-id"], added: [LATE] } } });
    served[0]?.send({ frame: { case: "heartbeat", value: {} } });
  });
  expect(container.textContent).not.toContain("first.example");
  expect(container.textContent).toContain("late.example");
  await act(async () => root.unmount());
});
