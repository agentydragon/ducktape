import { expect, it } from "vitest";

import { WatchCollection, WatchDeltaCollection, type CollectionFrame } from "./watch_collection";

type Item = { name: string; uid: string; version: number };
type Frame = CollectionFrame<Item, Item[], Pick<Item, "name" | "uid">>;

function collection(): WatchCollection<Item, Pick<Item, "name" | "uid">> {
  return new WatchCollection({
    kind: "Test item",
    key: (item) => item.name,
    removal: { key: (removed) => removed.name, matches: (held, removed) => held.uid === removed.uid },
    supersedes: (held, incoming) => incoming.version >= held.version,
  });
}

const item = (name: string, uid: string, version: number): Item => ({ name, uid, version });

function completed(items: Item[]): WatchCollection<Item, Pick<Item, "name" | "uid">> {
  const watched = collection();
  watched.apply<Item[]>({ case: "snapshot", value: items }, (chunk) => chunk);
  watched.apply<Item[]>({ case: "caughtUp" }, (chunk) => chunk);
  return watched;
}

it("builds the opening snapshot from upserts and treats a later caughtUp as a checkpoint", () => {
  const watched = collection();
  expect(watched.apply<Item[]>({ case: "upsert", value: item("test-a", "uid-a", 1) }, (chunk) => chunk)).toBe(false);
  expect(watched.apply<Item[]>({ case: "upsert", value: item("test-b", "uid-b", 1) }, (chunk) => chunk)).toBe(false);
  expect(watched.completed).toBe(false);
  expect(watched.apply<Item[]>({ case: "caughtUp" }, (chunk) => chunk)).toBe(true);
  expect(watched.apply<Item[]>({ case: "caughtUp" }, (chunk) => chunk)).toBe(false);
  expect(watched.snapshotValues()).toEqual([item("test-a", "uid-a", 1), item("test-b", "uid-b", 1)]);
});

it.each<[string, Frame]>([
  ["upsert repeating a key", { case: "upsert", value: item("test-a", "uid-a", 2) }],
  ["removal", { case: "removed", value: { name: "test-a", uid: "uid-a" } }],
])("fails a replay's %s sent before the snapshot completes", (_name, frame) => {
  const watched = collection();
  watched.apply<Item[]>({ case: "upsert", value: item("test-a", "uid-a", 1) }, (chunk) => chunk);
  expect(() => watched.apply(frame, (chunk) => chunk)).toThrow();
});

it("ignores a planned renewal and a removal naming a replaced UID", () => {
  const watched = completed([item("test-a", "uid-a", 1)]);
  expect(watched.apply<Item[]>({ case: "reconnectRequired" }, (chunk) => chunk)).toBe(false);
  expect(watched.apply<Item[]>({ case: "removed", value: { name: "test-a", uid: "uid-old" } }, (chunk) => chunk)).toBe(
    false
  );
  expect(watched.snapshotValues()).toEqual([item("test-a", "uid-a", 1)]);
});

it("replaces only a held item, with a newer version, once the snapshot completed", () => {
  const replaying = collection();
  expect(replaying.replace(item("test-a", "uid-a", 2))).toBe(false);

  const watched = completed([item("test-a", "uid-a", 2)]);
  expect(watched.replace(item("test-unheld", "uid-u", 1))).toBe(false);
  expect(watched.replace(item("test-a", "uid-a", 1))).toBe(false);
  expect(watched.replace(item("test-a", "uid-a", 3))).toBe(true);
  expect(watched.apply<Item[]>({ case: "upsert", value: item("test-a", "uid-a", 2) }, (chunk) => chunk)).toBe(false);
  expect(watched.snapshotValues()).toEqual([item("test-a", "uid-a", 3)]);
});

it("applies strict delta windows only after a complete snapshot", () => {
  const watched = new WatchDeltaCollection({ kind: "Test item", key: (value: Item) => value.name });
  expect(() => watched.apply({ case: "heartbeat" })).toThrow("heartbeat before snapshot");
  expect(() => watched.apply({ case: "delta", value: { added: [item("test-a", "uid-a", 1)], removed: [] } })).toThrow(
    "delta before snapshot"
  );
  expect(() =>
    watched.apply({ case: "snapshot", value: [item("test-a", "uid-a", 1), item("test-a", "uid-b", 1)] })
  ).toThrow("Duplicate Test item snapshot key test-a");
  expect(watched.apply({ case: "snapshot", value: [item("test-a", "uid-a", 1)] })).toBe(true);
  expect(() => watched.apply({ case: "delta", value: { added: [], removed: ["missing"] } })).toThrow(
    "removed an unknown key missing"
  );
  expect(() => watched.apply({ case: "delta", value: { added: [item("test-a", "uid-b", 2)], removed: [] } })).toThrow(
    "Duplicate Test item delta key test-a"
  );
  expect(watched.apply({ case: "delta", value: { added: [item("test-b", "uid-b", 1)], removed: ["test-a"] } })).toBe(
    true
  );
  expect(watched.apply({ case: "delta", value: { upserted: [item("test-b", "uid-b", 2)], removed: [] } })).toBe(true);
  expect(watched.apply({ case: "heartbeat" })).toBe(false);
  expect(watched.snapshotValues()).toEqual([item("test-b", "uid-b", 2)]);
});
