// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { type JSX, Suspense } from "react";
import { afterEach, expect, it, vi } from "vitest";

import { ActionIdentitySchema } from "../../../../action_service/api/contracts/action_service_pb";
import { CHUNK_LOAD_FAILED } from "../../../../../util/frontend/chunk_load";
import { cleanupMounted, mountReact, type Mounted } from "../../../../../util/frontend/testing/react";
import { ActionRendering, ActionRenderingChunk, ActionRenderingContext, useActionRendering } from "./dispatch";

const TEST_ACTION = create(ActionIdentitySchema, { group: "test-group", name: "test-action" });

afterEach(async () => {
  await cleanupMounted();
  vi.restoreAllMocks();
});

function Label(): JSX.Element {
  const label = useActionRendering().renderActionLabel(TEST_ACTION, {});
  return <p>{label ?? "generic label"}</p>;
}

function mountLabels(chunk: ActionRenderingChunk): Promise<Mounted> {
  return mountReact(
    <ActionRenderingContext.Provider value={chunk}>
      <Suspense fallback={<p>loading</p>}>
        <Label />
        <Label />
      </Suspense>
    </ActionRenderingContext.Provider>
  );
}

function labels(view: Mounted): string[] {
  return [...view.container.querySelectorAll("p")].map((node) => node.textContent ?? "");
}

it("fetches the renderers once, when a view first needs them", async () => {
  const importRendering = vi.fn(
    async () =>
      new ActionRendering(
        new Map([[TEST_ACTION.group, new Map([[TEST_ACTION.name, { fallbackLabel: "Custom label" }]])]])
      )
  );
  const chunk = new ActionRenderingChunk(importRendering);
  expect(importRendering).not.toHaveBeenCalled();

  const view = await mountLabels(chunk);

  await vi.waitFor(() => expect(labels(view)).toEqual(["Custom label", "Custom label"]));
  expect(importRendering).toHaveBeenCalledOnce();
});

it("gives every Action the generic view when the renderers do not load", async () => {
  vi.spyOn(console, "warn").mockImplementation(() => {});
  const failures = vi.fn();
  window.addEventListener(CHUNK_LOAD_FAILED, failures);

  const view = await mountLabels(
    new ActionRenderingChunk(() => Promise.reject(new Error("chunk removed by a rollout")))
  );

  await vi.waitFor(() => expect(labels(view)).toEqual(["generic label", "generic label"]));
  expect(failures).toHaveBeenCalledOnce();
  window.removeEventListener(CHUNK_LOAD_FAILED, failures);
});
