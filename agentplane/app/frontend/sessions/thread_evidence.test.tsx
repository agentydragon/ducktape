// @vitest-environment happy-dom

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  HistoryService,
  type ReadEntityEvidenceRequest,
  type ReadNativeFramesRequest,
  type ReadEntityEvidenceResponse,
} from "../../../history_service/api/history/history_service_pb";
import { rpcFetch, rpcRoute } from "../testing/connect_fetch";
import { act, type JSX } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { QueryClientProvider } from "@tanstack/react-query";

import { cleanupMounted, mountWithMantine } from "../../../../util/frontend/testing/react";
import { EvidencePanel, EvidenceToggle, ProjectionEpochContext, revealEvidenceOnTap } from "./thread_evidence";
import { ChronologicalDebugProvider } from "./chronological_debug";
import { createAppQueryClient } from "../transport/query";
import { testItem } from "./testing/entity";
import { ItemKind } from "../../../proto/event_pb";
import { RetainedDisclosureProvider } from "../../../../util/frontend/transcript/retained_disclosures";
import { deferred } from "../../../../util/frontend/testing/deferred";

const clients: ReturnType<typeof createAppQueryClient>[] = [];

afterEach(async () => {
  window.getSelection()?.removeAllRanges();
  await cleanupMounted();
  for (const client of clients.splice(0)) client.clear();
  vi.unstubAllGlobals();
});

function History(): JSX.Element {
  return (
    <div data-testid="history" onClick={revealEvidenceOnTap}>
      <div className="transcript-inspection-owner" data-testid="first">
        <p>First item</p>
        <button type="button">Control</button>
      </div>
      <div className="transcript-inspection-owner" data-testid="second">
        <p>Second item</p>
      </div>
      <div className="transcript-user-message-row" data-testid="input-row">
        <span data-testid="input-aside">Status</span>
        <div className="transcript-inspection-owner" data-testid="input-bubble">
          Message
        </div>
      </div>
      <div className="transcript-inspection-owner" data-testid="tool-owner">
        <div className="transcript-step-details">
          <button className="ui-disclosure-summary" data-testid="tool-summary">
            Bash
          </button>
        </div>
        <button className="transcript-inspection-toggle">Evidence</button>
      </div>
      <p data-testid="between">Between items</p>
    </div>
  );
}

async function mountHistory(): Promise<(testId: string) => HTMLElement> {
  const { container } = await mountWithMantine(<History />);
  return (testId) => container.querySelector<HTMLElement>(`[data-testid="${testId}"]`)!;
}

const revealed = (find: (testId: string) => HTMLElement): string[] =>
  ["first", "second"].filter((testId) => find(testId).hasAttribute("data-inspection-revealed"));

const tap = (element: HTMLElement): Promise<void> => act(async () => element.click());

it("marks the tapped item, moves the mark to the next one tapped, and clears it on a tap on nothing", async () => {
  const find = await mountHistory();

  await tap(find("first"));
  expect(revealed(find)).toEqual(["first"]);
  await tap(find("first"));
  expect(revealed(find)).toEqual(["first"]);
  await tap(find("second"));
  expect(revealed(find)).toEqual(["second"]);
  await tap(find("between"));
  expect(revealed(find)).toEqual([]);
});

it("leaves the mark alone for a tap on a control, or one that ends a text selection", async () => {
  const find = await mountHistory();
  await tap(find("first"));

  await tap(find("first").querySelector("button")!);
  expect(revealed(find)).toEqual(["first"]);

  window.getSelection()?.selectAllChildren(find("second"));
  await tap(find("second"));
  expect(revealed(find)).toEqual(["first"]);
});

it("reveals the tool inspector when a touch tap opens its disclosure heading", async () => {
  const find = await mountHistory();

  await tap(find("tool-summary"));

  expect(find("tool-owner").hasAttribute("data-inspection-revealed")).toBe(true);
});

it("selects a message bubble when the adjacent command gutter is tapped", async () => {
  const find = await mountHistory();
  await tap(find("input-aside"));
  expect(find("input-bubble").hasAttribute("data-inspection-revealed")).toBe(true);
  await tap(find("second"));
  expect(find("input-bubble").hasAttribute("data-inspection-revealed")).toBe(false);
});

async function mountEvidence(threadId: string) {
  const client = createAppQueryClient();
  clients.push(client);
  const entity = testItem(1, ItemKind.ASSISTANT_TEXT);
  const view = (id: string) => (
    <QueryClientProvider client={client}>
      <RetainedDisclosureProvider>
        <ChronologicalDebugProvider threadId={id}>
          <ProjectionEpochContext.Provider value="test-summary-epoch">
            <EvidenceToggle entity={entity} />
            <EvidencePanel threadId={id} entity={entity} />
          </ProjectionEpochContext.Provider>
        </ChronologicalDebugProvider>
      </RetainedDisclosureProvider>
    </QueryClientProvider>
  );
  const { container, rerender } = await mountWithMantine(view(threadId));
  return { container, render: (id: string) => rerender(view(id)) };
}

function control(container: HTMLElement, text: string): HTMLButtonElement {
  const button = [...container.querySelectorAll("button")].find((node) => node.textContent?.includes(text));
  if (button === undefined) throw new Error(`missing ${text} control`);
  return button;
}

it("loads evidence and raw frames lazily, retains failed pages, and preserves uint64 cursors", async () => {
  const requests: (ReadEntityEvidenceRequest | ReadNativeFramesRequest)[] = [];
  const laterPage = deferred<never>();
  const observation = 9007199254740993n;
  let rawAttempts = 0;
  const methods = HistoryService.method;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(methods.readNativeFrames, (request) => {
        requests.push(request);
        if (++rawAttempts === 1) throw new ConnectError("raw unavailable", Code.Unavailable);
        return create(methods.readNativeFrames.output, { frames: [{ sourceSequence: observation }] });
      }),
      rpcRoute(methods.readEntityEvidence, (request) => {
        requests.push(request);
        if (request.afterCursor === observation) return laterPage.promise;
        return create(methods.readEntityEvidence.output, {
          observations: [{ observationCursor: observation, hasNative: true }],
          nextAfterCursor: observation,
        });
      }),
    ])
  );
  const { container } = await mountEvidence("test-thread");
  expect(requests).toHaveLength(0);
  await tap(container.querySelector<HTMLButtonElement>('button[aria-label="Evidence"]')!);
  await vi.waitFor(() =>
    expect(container.querySelector(`[data-evidence-observation="${observation}"]`)).not.toBeNull()
  );
  expect(requests).toHaveLength(1);
  await tap(control(container, "Load more evidence"));
  expect(container.querySelector(`[data-evidence-observation="${observation}"]`)).not.toBeNull();
  await act(async () => laterPage.reject(new ConnectError("later page unavailable", Code.Unavailable)));
  await vi.waitFor(() => expect(container.textContent).toContain("later page unavailable"));
  expect(container.querySelector(`[data-evidence-observation="${observation}"]`)).not.toBeNull();
  // The summary's epoch, not the row's: the browser's own fold stamps none.
  expect(requests[1]).toMatchObject({ afterCursor: observation, projectionEpoch: "test-summary-epoch" });

  await tap(control(container, `Observation ${observation} raw frames`));
  await vi.waitFor(() => expect(container.textContent).toContain("raw unavailable"));
  expect(rawAttempts).toBe(1);
  await tap(control(container, "Retry raw frames"));
  await vi.waitFor(() => expect(container.textContent).toContain(`Raw frame ${observation} unavailable`));
  expect(container.textContent).not.toContain("raw unavailable");
  expect(requests.at(-1)).toMatchObject({ observationCursor: observation });
});

it("aborts an old session's read and ignores its late response after switching sessions", async () => {
  const oldResponse = deferred<ReadEntityEvidenceResponse>();
  const signals: AbortSignal[] = [];
  const method = HistoryService.method.readEntityEvidence;
  vi.stubGlobal(
    "fetch",
    rpcFetch([
      rpcRoute(method, ({ sessionId }, signal) => {
        signals.push(signal);
        return sessionId === "old-thread"
          ? oldResponse.promise
          : create(method.output, { observations: [{ observationCursor: 22n }] });
      }),
    ])
  );
  const { container, render } = await mountEvidence("old-thread");
  await tap(container.querySelector<HTMLButtonElement>('button[aria-label="Evidence"]')!);
  expect(signals).toHaveLength(1);
  await render("new-thread");
  await vi.waitFor(() => expect(container.querySelector('[data-evidence-observation="22"]')).not.toBeNull());
  expect(signals[0]!.aborted).toBe(true);
  await act(async () => oldResponse.resolve(create(method.output, { observations: [{ observationCursor: 11n }] })));
  expect(container.querySelector('[data-evidence-observation="11"]')).toBeNull();
  expect(container.querySelector('[data-evidence-observation="22"]')).not.toBeNull();
});
