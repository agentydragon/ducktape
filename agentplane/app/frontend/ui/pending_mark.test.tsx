// @vitest-environment happy-dom
import { QueryClientProvider, useMutation } from "@tanstack/react-query";
import { act, type JSX } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { cleanupMounted, renderWithMantine } from "../../../../util/frontend/testing/react";
import { createAppQueryClient, itemMutation } from "../transport/query";
import { PendingMark } from "./pending_mark";

let answer: (() => void) | undefined;

beforeEach(() => vi.useFakeTimers({ now: new Date(2026, 0, 1, 17, 21, 4) }));

afterEach(async () => {
  answer?.();
  await cleanupMounted();
  vi.useRealTimers();
});

function Rename(): JSX.Element {
  const change = itemMutation("connection", "test-id", "rename", "Rename test-client");
  const { mutate } = useMutation({ ...change, mutationFn: () => new Promise<void>((resolve) => (answer = resolve)) });
  return (
    <>
      <button type="button" onClick={() => mutate()}>
        Rename
      </button>
      <PendingMark mutationKey={change.mutationKey} />
    </>
  );
}

it("marks a change in flight by its label from 200 ms, until it is answered", async () => {
  const container = await renderWithMantine(
    <QueryClientProvider client={createAppQueryClient()}>
      <Rename />
    </QueryClientProvider>
  );
  const mark = () => container.querySelector('[role="status"]');
  await act(async () => container.querySelector("button")!.click());

  await act(async () => vi.advanceTimersByTime(199));
  expect(mark()).toBeNull();
  await act(async () => vi.advanceTimersByTime(1));
  expect(mark()?.getAttribute("aria-label")).toBe("Rename test-client");

  await act(async () => answer?.());
  await act(async () => vi.advanceTimersByTime(0));
  expect(mark()).toBeNull();
});
