// @vitest-environment happy-dom
import { MantineProvider } from "@mantine/core";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";

import { stubWatchFetch } from "../testing/watch";
import { EgressLog } from "./egress";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("reads exact Identity snapshots, clears on disconnect, and cancels for a same-name successor", async () => {
  vi.useFakeTimers();
  const fetch = stubWatchFetch();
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
  await act(async () => render("first"));
  expect(Object.fromEntries(fetch.served[0]!.url.searchParams)).toEqual({
    "filter.exactIdentity.name": "agent",
    "filter.exactIdentity.uid": "first",
  });
  expect(container.textContent).toContain("across all Sandboxes using this incarnation");
  await act(async () =>
    fetch.served[0]?.send({
      snapshot: {
        decisions: [
          {
            eventId: "first-id",
            at: "2026-09-02T10:00:01Z",
            method: "GET",
            host: "first.example",
            port: 443,
            outcome: "OUTCOME_ALLOW",
          },
        ],
      },
    })
  );
  expect(container.textContent).toContain("first.example");
  await act(async () =>
    fetch.served[0]?.send({
      delta: {
        removedEventIds: ["first-id"],
        added: [
          {
            eventId: "second-id",
            at: "2026-09-02T09:00:00Z",
            method: "GET",
            host: "late.example",
            port: 443,
            outcome: "OUTCOME_DENY",
          },
        ],
      },
    })
  );
  expect(container.textContent).not.toContain("first.example");
  expect(container.textContent).toContain("late.example");
  await act(async () => fetch.served[0]?.drop());
  expect(container.textContent).not.toContain("late.example");
  expect(container.textContent).toContain("unavailable");
  await act(async () => render("second"));
  expect(fetch.served[0]?.signal?.aborted).toBe(true);
  expect(Object.fromEntries(fetch.served[1]!.url.searchParams)).toEqual({
    "filter.exactIdentity.name": "agent",
    "filter.exactIdentity.uid": "second",
  });
  await act(async () => fetch.served[1]?.send({ snapshot: { decisions: [] } }));
  expect(container.textContent).toContain("No decisions yet.");
  await act(async () => root.unmount());
});
