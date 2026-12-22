import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import {
  movedLeaf,
  previewAfterRefusal,
  previewMove,
  refuseMove,
  refuseStagedSchedule,
  stageMove,
  strictRefusal,
} from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "opaque_initializer");

function importsOf(file) {
  return parseModule(file)
    .body.filter((stmt) => stmt.type === "ImportDeclaration")
    .map((stmt) => [stmt.source.value, stmt.specifiers.map((spec) => spec.local.name).toSorted()]);
}

test("move a factory call and a getter, preserving order, receiver, and object identity", () => {
  const source = path.join(fixture, "entry.mjs");
  const host = path.join(fixture, "host.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "opaque-initializer-split");
  const verdict = previewAfterRefusal([source, path.join(fixture, "operation.json"), out], {
    level: "all-outcomes",
    stop: "registry",
  });
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "seed.mjs", "token.mjs"]);

  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(importsOf(entry), [["./token.mjs", ["current", "token"]]]);
  assert.deepEqual(importsOf(path.join(out, "token.mjs")), [["./seed.mjs", ["seed"]]]);
  const original = observeModule(source, host);
  assert.deepEqual(original, {
    output: "read make true\ncall make true 7\nread current true\nsame object true\n",
    exports: { result: true },
  });
  assert.deepEqual(observeModule(entry, host), original);
});

function operation(units) {
  return {
    source: "entry.mjs",
    target: "worker.mjs",
    units,
    importOrder: [],
    imports: { "entry.mjs": ["worker.mjs"] },
  };
}

test("refuse to evaluate the getter before the factory and publish no files", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "early-getter-"));
  const request = path.join(tmp, "move.json");
  writeFileSync(request, JSON.stringify([operation([2])]));
  const out = path.join(tmp, "out");
  refuseStagedSchedule([path.join(fixture, "entry.mjs"), request, out], "structural_initializer_may_throw_ahead");
});

test("allow a deferred write co-located with its binding and reject a cross-module write", () => {
  const source = "const n = 7; const value = factory(() => n++); export const result = value;";
  const { entry, emitted } = previewMove(source, [0, 1], movedLeaf, { level: "all-outcomes", stop: "factory" });
  const host = path.join(path.dirname(entry), "factory.mjs");
  writeFileSync(host, "globalThis.factory = callback => { try { callback(); } catch (error) { return error.name; } };");
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "", exports: { result: "TypeError" } });
  assert.deepEqual(observeModule(emitted, host), original);
  assert.match(refuseMove(source, [0], movedLeaf).reason, /assignment to imported binding n/);
});

test("refuse opaque initializers requiring the original module context", () => {
  assert.match(
    refuseMove("const value = factory(import.meta.url); export const result = value;", [0], movedLeaf).reason,
    /unit 0 uses import\(\) or import\.meta and must stay/
  );
});

test("refuse direct eval in a factory argument before checking the move", () => {
  const { entry, operation, out } = stageMove(
    'const value = factory(eval("x")); export const result = value;',
    [0],
    movedLeaf
  );
  assert.match(strictRefusal([entry, operation, out]).reason, /direct `eval`/);
});
