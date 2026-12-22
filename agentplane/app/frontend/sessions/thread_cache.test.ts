// @vitest-environment happy-dom

import { IDBFactory } from "fake-indexeddb";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

let factory: IDBFactory;

beforeEach(() => {
  factory = new IDBFactory();
  // The connection is per page: each case loads the module fresh, as a new page would.
  vi.resetModules();
  Object.defineProperty(navigator, "storageBuckets", {
    configurable: true,
    value: { keys: () => Promise.resolve(["agentplane-history"]), open: () => Promise.resolve({ indexedDB: factory }) },
  });
});

afterEach(() => {
  Reflect.deleteProperty(navigator, "storageBuckets");
});

/** A page from before the binary cache, frozen in the background: it never closes on versionchange. */
function openOldPage(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = factory.open("agentplane-history-v1", 2);
    request.onupgradeneeded = () => {
      for (const store of ["entries", "usage", "totals"]) request.result.createObjectStore(store);
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
}

it("opens while an older page holds the retired cache, and deletes that once the page closes", async () => {
  const old = await openOldPage();
  const { ThreadCache } = await import("./thread_cache");

  const cache = await ThreadCache.open("account", "thread-beside-an-old-page", "epoch");
  expect(cache).not.toBeNull();
  expect(await cache!.readWindow()).toBeNull();

  old.close();
  await vi.waitFor(async () => {
    expect((await factory.databases()).map((db) => db.name)).not.toContain("agentplane-history-v1");
  });
});

it("keeps a saved window for the next page", async () => {
  const window = {
    rows: [["entity-key", new Uint8Array([1, 2, 3])]] as [string, Uint8Array][],
    lowest: "entity-key",
    highest: "entity-key",
    exhausted: true,
    position: { handle: "shape-handle", offset: "0_0" as const },
  };
  const first = await (await import("./thread_cache")).ThreadCache.open("account", "reopened-thread", "epoch");
  await first!.readWindow();
  await first!.saveWindow(window);

  vi.resetModules();
  const next = await (await import("./thread_cache")).ThreadCache.open("account", "reopened-thread", "epoch");
  expect(await next!.readWindow()).toEqual(window);
});
