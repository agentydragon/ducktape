import assert from "node:assert/strict";
import { copyFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import {
  movedReadingEntry,
  movedLeaf,
  certifyMove,
  previewAfterRefusal,
  refuseMove,
  stageMove,
  strictRefusal,
} from "../../check_move.mjs";

const earlyLeaf = { target: "early.mjs", importOrder: [], imports: { "entry.mjs": ["early.mjs"] } };

const fixture = path.join(import.meta.dirname, "../../fixtures", "computed_keys");
const host = path.join(import.meta.dirname, "../../fixtures", "computed_initializer", "host.mjs");

test("refuse strict publication across unsupported report and observe the placement preview in Node", () => {
  const out = path.join(process.env.TEST_TMPDIR, "computed-keys");
  const verdict = previewAfterRefusal([path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out], {
    level: "up-to-stop",
    stop: "report",
  });
  assert.equal(verdict.status, "accepted");
  const consumer = path.join(fixture, "consumer.mjs");
  const original = observeModule(consumer, host);
  assert.deepEqual(original, {
    output: '["sizes"]\n{"6":"six","s":100,"l":1000,"null":true} 6,s,l,null\n',
    exports: {},
  });
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  assert.deepEqual(observeModule(emittedConsumer, host), original);
});

test("move computed primitive keys across a disjoint observable write", () => {
  // The var initializer writes the linked cell from undefined to "sizes".
  // Unit 3 must cross that write to join the two key suppliers.
  const source = `var small = "s";
    const large = "l";
    var observed = "sizes";
    var sizes = { [small]: 100, [large]: 1e3, [2 * 3]: "six", [null]: true };
    export { sizes, observed };`;
  const { entry, operation, out } = stageMove(source, [0, 1, 3], earlyLeaf);
  certifyMove(entry, operation, out);
  const sizes = { 6: "six", s: 100, l: 1000, null: true };
  assert.deepEqual(observeModule(path.join(out, "early.mjs")), { output: "", exports: { sizes } });
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), { output: "", exports: { sizes, observed: "sizes" } });
    const consumer = path.join(path.dirname(file), "consumer.mjs");
    copyFileSync(path.join(fixture, "consumer.mjs"), consumer);
    assert.deepEqual(observeModule(consumer), {
      output: '{"6":"six","s":100,"l":1000,"null":true} 6,s,l,null\n',
      exports: {},
    });
  }
});

test("refuse moving computed keys ahead of a write to the key", () => {
  const source = `var small = "s"; const large = "l"; small = "changed";
    var sizes = { [small]: 100, [large]: 1e3, [2 * 3]: "six", [null]: true };
    export { sizes };`;
  const { entry, operation, out } = stageMove(source, [0, 1, 3], earlyLeaf);
  assert.deepEqual(observeModule(entry), {
    output: "",
    exports: { sizes: { 6: "six", changed: 100, l: 1000, null: true } },
  });
  strictRefusal([entry, operation, out]);
});

test("refuse a computed key that reads a binding before its initialization", () => {
  // The worker runs first and reads `key` before the entry declares it.
  const source =
    '!(function () { globalThis.seen = "prologue"; })(); const key = "k"; const table = { [key]: 1 }; export { table, key };';
  const verdict = refuseMove(source, [2], movedReadingEntry);
  assert.match(verdict.reason, /unit 2 may read a binding before its initialization \(TDZ\)/);
});

for (const kind of ["const", "var"]) {
  test(`refuse a computed key whose ${kind} binding holds an object with toString`, () => {
    const source = `${kind} key = { toString() { return "k"; } }; report(0); const table = { [key]: 1 }; export { table };`;
    const verdict = refuseMove(source, [0, 2], movedLeaf);
    assert.match(verdict.reason, /unit 2 reads a computed key that may not hold a primitive/);
  });
}
