import assert from "node:assert/strict";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import {
  movedLeaf,
  movedReadingEntry,
  certify,
  refuseStagedSchedule,
  stageMove,
  strictRefusal,
} from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/graph_exchange");

const scalar = "const scale = 3;";
const array = "const values = [2, 4];";
const result = "export const total = values[0] * scale;";

for (const [first, second] of [
  [array, scalar],
  [scalar, array],
]) {
  test(`exchange independent initializers: ${second} before ${first}`, () => {
    const { entry, operation, out } = stageMove([first, second, result].join("\n"), [1], movedLeaf);
    const original = observeModule(entry);
    assert.deepEqual(original, { exports: { total: 6 }, output: "" });
    certify(entry, operation, out);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}

test("advancing an array that reads the scalar would hit its temporal dead zone", () => {
  const dependent = "const values = [scale, 4];";
  const { entry, operation, out } = stageMove([scalar, dependent, result].join("\n"), [1], movedReadingEntry);
  assert.deepEqual(observeModule(entry), { exports: { total: 9 }, output: "" });
  const verdict = strictRefusal([entry, operation, out]);
  assert.notEqual(verdict.guarantee, "all-outcomes");
  const reordered = stageMove([dependent, scalar, result].join("\n"), [1], movedLeaf);
  assert.deepEqual(observeModule(reordered.entry), { output: "", error: "ReferenceError" });
});

const offset = "const offset = 5;";
const sum = "export const total = values[0] * scale + values[1] * offset;";

test("a certified scalar swap cannot carry a dependent array past its supplier", () => {
  const dependent = "const values = [scale, 4];";
  const source = [scalar, offset, dependent, sum].join("\n");
  const first = stageMove(source, [1], movedLeaf);
  certify(first.entry, first.operation, first.out);
  assert.deepEqual(observeModule(path.join(first.out, "entry.mjs")), { exports: { total: 29 }, output: "" });

  // Moving offset and values together also requires values to cross scale.
  const { entry, operation, out } = stageMove(source, [1, 2], movedReadingEntry);
  const verdict = strictRefusal([entry, operation, out]);
  assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
  writeFileSync(entry, [offset, dependent, scalar, sum].join("\n"));
  assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
});

for (const [direction, declarations, units, moved] of [
  ["ahead of", [scalar, offset, array], [2], { values: [2, 4] }],
  ["behind", [array, scalar, offset], [1, 2], { scale: 3, offset: 5 }],
]) {
  test(`exchange a literal array ${direction} two independent scalars`, () => {
    const { entry, operation, out } = stageMove([...declarations, sum].join("\n"), units, movedLeaf);
    const original = observeModule(entry);
    assert.deepEqual(original, { exports: { total: 26 }, output: "" });
    const verdict = certify(entry, operation, out);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
    assert.deepEqual(observeModule(path.join(out, "moved.mjs")), { exports: moved, output: "" });
  });
}

for (const [elements, total] of [
  ["scale, 4", 29],
  ["2, offset", 31],
]) {
  test(`refuse to advance [${elements}] past its input and an independent scalar`, () => {
    const dependent = `const values = [${elements}];`;
    const { entry, operation, out } = stageMove([scalar, offset, dependent, sum].join("\n"), [2], movedReadingEntry);
    assert.deepEqual(observeModule(entry), { exports: { total }, output: "" });
    const verdict = strictRefusal([entry, operation, out]);
    assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
    writeFileSync(entry, [dependent, scalar, offset, sum].join("\n"));
    assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
  });
}

for (const [entry, trace, modules] of [
  ["values.mjs", ["values", 42, 5, 12], ["right.mjs", "trace.mjs", "values.mjs"]],
  [
    "consumer.mjs",
    ["startup", "values", 42, 5, 12, "consumer", 59],
    ["consumer.mjs", "right.mjs", "startup.mjs", "trace.mjs", "values.mjs"],
  ],
]) {
  test(`move right across two initializers using ${entry} as the input`, () => {
    const input = path.join(fixture, entry);
    const out = path.join(process.env.TEST_TMPDIR, entry);
    let recipe = path.join(fixture, "operations.json");
    if (entry === "values.mjs") {
      recipe = path.join(process.env.TEST_TMPDIR, "values-only.json");
      writeFileSync(
        recipe,
        JSON.stringify([
          {
            source: "values.mjs",
            target: "right.mjs",
            units: [3],
            importOrder: [],
            imports: { "values.mjs": ["trace.mjs", "right.mjs"] },
          },
        ])
      );
    }
    const verdict = certify(input, recipe, out);
    assert.deepEqual(verdict.modules.toSorted(), modules);
    const original = observeModule(input);
    assert.deepEqual(original, { exports: { total: 59, trace }, output: "" });
    assert.deepEqual(observeModule(path.join(out, entry)), original);
    assert.deepEqual(observeModule(path.join(out, "right.mjs")), { exports: { right: 12 }, output: "" });
  });
}

test("refuse to move right ahead of the initializer it reads", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "dependent-"));
  for (const name of ["consumer.mjs", "startup.mjs", "trace.mjs"])
    copyFileSync(path.join(fixture, name), path.join(dir, name));
  const recipe = path.join(dir, "operations.json");
  writeFileSync(
    recipe,
    JSON.stringify([
      {
        source: "values.mjs",
        target: "right.mjs",
        units: [3],
        importOrder: ["values.mjs"],
        imports: { "values.mjs": ["trace.mjs", "right.mjs"], "consumer.mjs": ["startup.mjs", "values.mjs"] },
      },
    ])
  );
  const values = path.join(dir, "values.mjs");
  const entry = path.join(dir, "consumer.mjs");
  const middle = "const middle = 2 + 3;";
  const right = "const right = middle + 7;";
  const provider = (first, second) => `import { trace } from "./trace.mjs";
    const left = 6 * 7;
    ${first}
    ${second}
    export const total = left + middle + right;
    export { trace };`;
  writeFileSync(values, provider(middle, right));
  refuseStagedSchedule([entry, recipe, path.join(dir, "out")], "structural_non_local_allocation");
  assert.deepEqual(observeModule(entry), { output: "", exports: { total: 59, trace: ["startup", "consumer", 59] } });
  writeFileSync(values, provider(right, middle));
  assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
});

const scaledArray = "const values = [scale, 4];";

for (const [first, second, moved] of [
  [offset, scaledArray, { scale: 3, values: [3, 4] }],
  [scaledArray, offset, { scale: 3, offset: 5 }],
]) {
  test(`exchange after initializing scale: move ${second} before ${first}`, () => {
    const { entry, operation, out } = stageMove([scalar, first, second, sum].join("\n"), [0, 2], movedLeaf);
    const original = observeModule(entry);
    assert.deepEqual(original, { exports: { total: 29 }, output: "" });
    const verdict = certify(entry, operation, out);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
    assert.deepEqual(observeModule(path.join(out, "moved.mjs")), { exports: moved, output: "" });
  });
}

test("exchange an array reading an imported numeric alias across an independent scalar", () => {
  const imported = 'import { factor as scale } from "./provider.mjs";';
  const { entry, operation, out } = stageMove([imported, offset, scaledArray, sum].join("\n"), [2], movedLeaf);
  writeFileSync(path.join(path.dirname(entry), "provider.mjs"), "export const factor = 3;");
  writeFileSync(
    operation,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "moved.mjs",
        units: [2],
        importOrder: ["provider.mjs"],
        imports: { "entry.mjs": ["provider.mjs", "moved.mjs"] },
      },
    ])
  );
  const original = observeModule(entry);
  assert.deepEqual(original, { exports: { total: 29 }, output: "" });
  certify(entry, operation, out);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

for (const [prefix, supplier, values, total] of [
  [offset, scalar, scaledArray, 29],
  [scalar, offset, "const values = [scale, offset];", 34],
]) {
  test(`refuse to advance ${values} across its supplier ${supplier}`, () => {
    const { entry, operation, out } = stageMove([prefix, supplier, values, sum].join("\n"), [0, 2], movedLeaf);
    assert.deepEqual(observeModule(entry), { exports: { total }, output: "" });
    const verdict = strictRefusal([entry, operation, out]);
    assert.notEqual(verdict.guarantee, "all-outcomes");
    writeFileSync(entry, [prefix, values, supplier, sum].join("\n"));
    assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
  });
}
