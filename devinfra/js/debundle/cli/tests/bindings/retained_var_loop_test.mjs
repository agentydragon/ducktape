import assert from "node:assert/strict";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import { certify, strictRefusal } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "retained_var_loop");

for (const [name, operations, modules] of [
  [
    "a retained loop keeps its var cells while a constant it reads moves",
    "operations.json",
    ["entry.mjs", "letters.mjs"],
  ],
  ["a loop moves with its var cells and their writer", "move_loop.json", ["entry.mjs", "loop.mjs"]],
]) {
  test(name, () => {
    const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "loop-")), "split");
    const verdict = certify(path.join(fixture, "entry.mjs"), path.join(fixture, operations), out);
    assert.deepEqual(verdict.modules.toSorted(), modules);
    const original = observeModule(path.join(fixture, "consumer.mjs"));
    assert.deepEqual(original, { output: '3 c {"a":"A","b":"B","c":"C"}\n4\n', exports: {} });
    copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
    assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  });
}

test("a loop redeclaring a var stays with that var while a constant it reads moves", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "loop-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, "var i = 5; const n = 2; for (var i = 0; i < n; i++) {} export { i };");
  writeFileSync(
    ops,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "worker.mjs",
        units: [1],
        importOrder: [],
        imports: { "entry.mjs": ["worker.mjs"] },
      },
    ])
  );
  certify(entry, ops, out);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
});

for (const [name, source, units, importOrder, reason] of [
  [
    "writer moved away from the loop's var",
    "for (var i = 0; i < 2; i++) {} i = 10; export { i };",
    [1],
    ["entry.mjs"],
    /assignment to imported binding i/,
  ],
  [
    "loop moved away from a writer of its var",
    "const n = 2; for (var i = 0; i < n; i++) {} i = 10; export { i };",
    [0, 1],
    [],
    /assignment to imported binding i/,
  ],
  [
    "outer var moved away from the retained loop that writes it",
    "var total = 0; const n = 3; for (var i = 0; i < n; i++) { total += i; } export { total, i };",
    [0],
    [],
    /assignment to imported binding total/,
  ],
  [
    "reader of a retained loop's var moved into a module the entry imports",
    "const n = 3; var total = 0; for (var i = 0; i < n; i++) { total += i; } const read = () => total; export { read };",
    [3],
    ["entry.mjs"],
    /entry exports .*extra 1: "total"/,
  ],
]) {
  test("refuse " + name, () => {
    const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "loop-"));
    const entry = path.join(tmp, "entry.mjs");
    const ops = path.join(tmp, "operations.json");
    const out = path.join(tmp, "split");
    writeFileSync(entry, source);
    writeFileSync(
      ops,
      JSON.stringify([
        { source: "entry.mjs", target: "moved.mjs", units, importOrder, imports: { "entry.mjs": ["moved.mjs"] } },
      ])
    );
    const verdict = strictRefusal([entry, ops, out]);
    assert.equal(verdict.refusal.operation, 1);
    assert.match(verdict.reason, reason);
  });
}
