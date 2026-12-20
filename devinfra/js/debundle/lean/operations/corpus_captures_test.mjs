import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

const fixture = "captures_replacement";

function exercise(api) {
  const initial = api.apply(10);
  const plusThree = api.replace(3);
  const first = api.apply(10);
  api.replace(-2);
  return [initial, first, api.apply(10), plusThree(10), api.original(10)];
}

test("replacement updates the live dispatcher but preserves earlier function values", async () => {
  const { entry, importOutput, verdict } = runSpec(fixture);
  assert.ok(verdict.moves.length > 0);
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual(exercise(api), [10, 13, 8, 13, 10]);
  }
});

test("moving the function binding without its writer would assign to an import", () => {
  const { verdict } = runSpec(fixture, { config: "separated.yaml", expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/i);
});

const startup = { ecmascript: true, flags: ["--renames=off"] };
for (const [file, snapshot, calls, answer] of [
  ["constant.mjs", 0, 0, 42],
  ["capture.mjs", 3, 3, 3],
  ["extra.mjs", 3, 3, 42],
  ["identity.mjs", 3, 3, 21],
  ["argument.mjs", 0, 0, 42],
  ["read.mjs", 3, 3, 45],
  ["write.mjs", 0, 1, 42],
  ["entry.mjs", 0, 1, 42],
]) {
  for (const config of ["config.yaml", "safe.yaml"]) {
    test(`startup call in ${file} preserves the counter and snapshot with ${config}`, async () => {
      const { entry, ast, importOutput, verdict } = runSpec("captures_startup", { ...startup, entry: file, config });
      // Both orders yield the same exports. Check which one was actually emitted.
      if (file === "write.mjs") {
        const requests = (module) =>
          ast(module)
            .body.filter((s) => s.source)
            .map((s) => s.source.value);
        const order =
          config === "safe.yaml" ? ["cell", "snapshot", "result", "marker"] : ["cell", "snapshot", "marker", "result"];
        assert.deepEqual(
          requests(file),
          order.map((owner) => "./main/" + owner + ".mjs")
        );
        for (const owner of ["cell", "marker"]) assert.deepEqual(requests("main/" + owner + ".mjs"), []);
        for (const owner of ["snapshot", "result"])
          assert.deepEqual(requests("main/" + owner + ".mjs"), ["./cell.mjs"]);
      }
      assert.ok(verdict.moves.length > 0);
      for (const api of [await import(entry), await importOutput()]) {
        assert.deepEqual({ ...api }, { snapshot, calls, marker: 1, answer });
      }
    });
  }
}

test("advancing a read-only call before its snapshot preserves both live values", async () => {
  const { entry, importOutput } = runSpec("captures_startup", {
    ...startup,
    entry: "capture.mjs",
    config: "unsafe.yaml",
  });
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual({ ...api }, { snapshot: 3, calls: 3, marker: 1, answer: 3 });
  }
});

for (const entry of ["write.mjs", "entry.mjs"]) {
  test(`advancing the call in ${entry} before the snapshot would change the snapshot to 1`, () => {
    const { verdict } = runSpec("captures_startup", { ...startup, entry, config: "unsafe.yaml", expected: 1 });
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  });
}
