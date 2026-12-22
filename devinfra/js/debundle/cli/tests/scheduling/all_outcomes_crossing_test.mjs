import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

import {
  movedLeaf,
  movedReadingEntry,
  placement,
  certify,
  refuseFirstOperation,
  strictRefusal,
} from "../../check_move.mjs";

// Move `const moved = "marker"` ahead of one retained unit that completes
// normally. `CoreJS.IndepSwap.Indep.swap` proves all-outcomes for such an
// exchange when both units complete or exhaust their bound and neither reads
// what the other writes.

function split(source, units, layout) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "crossing-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", units, ...layout }]));
  return { entry, ops, out };
}

const crossed = [
  ["a primitive initializer", "const retained = 1;"],
  ["an empty object literal", "const retained = {};"],
  ["an array literal", "const retained = [1, 2];"],
  ["an empty class", "class retained {}"],
  [
    "a class with methods and a literal static field",
    'class retained { static limit = 3; get size() { return 1; } run() { return "run"; } }',
  ],
  ["a regular expression literal", "const retained = /a/;"],
];

for (const [name, retained] of crossed) {
  test(`move a string constant ahead of ${name} with all-outcomes`, () => {
    const source = `${retained}\nconst moved = "marker";\nexport { moved };\n`;
    const { entry, ops, out } = split(source, [1], movedLeaf);
    certify(entry, ops, out);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")).exports, observeModule(entry).exports);
  });
}

const marker = 'const moved = "marker";';
const call = "const retained = make();";
const publish = "export { retained, moved };";

for (const [first, second, units] of [
  [call, marker, [2]],
  // Keep the private callee with the call to avoid importing it from the entry.
  [marker, call, [0, 2]],
]) {
  test(`exchange a local constant-returning call: ${second} before ${first}`, () => {
    const source = ["function make() { return 1; }", first, second, publish].join("\n");
    const { entry, ops, out } = split(source, units, movedLeaf);
    const verdict = certify(entry, ops, out);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
    const original = observeModule(entry);
    assert.deepEqual(original, { exports: { retained: 1, moved: "marker" }, output: "" });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}

for (const [first, second, units] of [
  [call, marker, [1, 2, 4]],
  [marker, call, [0, 1, 2, 4]],
]) {
  test(`after a separate write, exchange ${second} before ${first}`, () => {
    const source = [
      "function make() { return 1; }",
      "let count = 0;",
      "count = 2;",
      first,
      second,
      "export { count, retained, moved };",
    ].join("\n");
    const { entry, ops, out } = split(source, units, movedLeaf);
    const verdict = certify(entry, ops, out);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
    const original = observeModule(entry);
    assert.deepEqual(original, { exports: { count: 2, retained: 1, moved: "marker" }, output: "" });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}

function observeAlias(entry, ...preloads) {
  const consumer = path.join(path.dirname(entry), "consumer.mjs");
  writeFileSync(
    consumer,
    'import { make, alias, retained, moved } from "./entry.mjs";\n' +
      "export { retained, moved }; export const same = alias === make; export const value = alias();"
  );
  return observeModule(consumer, ...preloads);
}

for (const [read, first, second] of [
  ["make", call, marker],
  ["make ? make : null", marker, call],
]) {
  test(`exchange the call and marker after saving ${read}`, () => {
    const source = [
      "function make() { return 1; }",
      `const alias = ${read};`,
      first,
      second,
      "export { make, alias, retained, moved };",
    ].join("\n");
    const { entry, ops, out } = split(source, [0, 1, 3], movedLeaf);
    const verdict = certify(entry, ops, out);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
    const original = observeAlias(entry);
    assert.deepEqual(original, { exports: { retained: 1, moved: "marker", same: true, value: 1 }, output: "" });
    assert.deepEqual(observeAlias(path.join(out, "entry.mjs")), original);
  });
}

const savedCall = "const retained = alias();";

for (const [first, second] of [
  [savedCall, marker],
  [marker, savedCall],
]) {
  test(`exchange the saved call and marker: ${second} before ${first}`, () => {
    const source = [
      "function make() { return 1; }",
      "const alias = make;",
      first,
      second,
      "export { make, alias, retained, moved };",
    ].join("\n");
    const { entry, ops, out } = split(source, [0, 1, 3], movedLeaf);
    const original = observeAlias(entry);
    assert.deepEqual(original, { exports: { retained: 1, moved: "marker", same: true, value: 1 }, output: "" });
    const verdict = certify(entry, ops, out);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
    assert.deepEqual(observeAlias(path.join(out, "entry.mjs")), original);
  });
}

test("a setter can replace the supplier before the call is saved", () => {
  const program = (first, second) =>
    [
      "function make() { return 1; }",
      "function replace() { make = () => moved; }",
      'if (typeof replaceFactory !== "undefined") replace();',
      "const alias = make;",
      first,
      second,
      "export { make, alias, retained, moved };",
    ].join("\n");
  const units = [0, 1, 2, 3, 5];
  const { entry, ops, out } = split(program(savedCall, marker), units, movedLeaf);
  const reordered = split(program(marker, savedCall), units, movedLeaf).entry;
  assert.deepEqual(observeAlias(entry), observeAlias(reordered));
  const replace = path.join(path.dirname(entry), "replace.mjs");
  writeFileSync(replace, "globalThis.replaceFactory = true;");
  assert.deepEqual(observeAlias(entry, replace), { output: "", error: "ReferenceError" });
  assert.deepEqual(observeAlias(reordered, replace), {
    exports: { retained: "marker", moved: "marker", same: true, value: "marker" },
    output: "",
  });
  const verdict = strictRefusal([entry, ops, out]);
  assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange units 4 and 5\b/);
});

test("a captured setter can replace the callee on an unrecorded branch", () => {
  const program = (first, second) =>
    [
      "function make() { return 1; }",
      "const alias = make;",
      "function setFactory(next) { make = next; }",
      'if (typeof replaceFactory !== "undefined") setFactory(() => moved);',
      first,
      second,
      "export { make, alias, retained, moved };",
    ].join("\n");
  const units = [0, 1, 2, 3, 5];
  const { entry, ops, out } = split(program(call, marker), units, movedLeaf);
  // The proposed order is a separate Node control, never published by the CLI.
  const reordered = split(program(marker, call), units, movedLeaf).entry;
  const original = observeAlias(entry);
  assert.deepEqual(original, { exports: { retained: 1, moved: "marker", same: true, value: 1 }, output: "" });
  assert.deepEqual(observeAlias(reordered), original);
  const replace = path.join(path.dirname(entry), "replace.mjs");
  writeFileSync(replace, "globalThis.replaceFactory = true;");
  assert.deepEqual(observeAlias(entry, replace), { output: "", error: "ReferenceError" });
  assert.deepEqual(observeAlias(reordered, replace), {
    exports: { retained: "marker", moved: "marker", same: false, value: 1 },
    output: "",
  });
  const verdict = strictRefusal([entry, ops, out]);
  assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange units 4 and 5\b/);
});

for (const [name, body, error] of [
  ["reads the marker", "return moved;", "ReferenceError"],
  ["throws before initialization", "throw new Error();", "Error"],
]) {
  test(`refuse to advance the marker when the callee ${name}`, () => {
    const source = [`function make() { ${body} }`, call, marker, publish].join("\n");
    const { entry, ops, out } = split(source, [2], movedLeaf);
    assert.deepEqual(observeModule(entry), { output: "", error });
    const verdict = strictRefusal([entry, ops, out]);
    assert.notEqual(verdict.guarantee, "all-outcomes");
  });
}

test("a replaced callee cannot use the hoisted function's return proof", () => {
  const source = ["function make() { return 1; }", "make = () => moved;", call, marker, publish].join("\n");
  const { entry, ops, out } = split(source, [3], movedLeaf);
  assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
  strictRefusal([entry, ops, out]);
});

test("one successful import cannot justify a conditional callee replacement", () => {
  const source = [
    "function make() { return 1; }",
    'if (typeof replaceFactory !== "undefined") make = () => moved;',
    call,
    marker,
    publish,
  ].join("\n");
  // Keep the conditional write with its binding. Only the call and marker exchange.
  const { entry, ops, out } = split(source, [0, 1, 3], movedLeaf);
  assert.deepEqual(observeModule(entry), { exports: { retained: 1, moved: "marker" }, output: "" });
  const replace = path.join(path.dirname(entry), "replace.mjs");
  writeFileSync(replace, "globalThis.replaceFactory = true;");
  assert.deepEqual(observeModule(entry, replace), { output: "", error: "ReferenceError" });
  const verdict = strictRefusal([entry, ops, out]);
  assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange units 2 and 3\b/);
});

test("a moved initializer cannot cross a write to a binding it reads", () => {
  const source = "let base = 1;\nbase = 2;\nconst moved = base;\nexport { moved };\n";
  const { entry, ops, out } = split(source, [2], movedReadingEntry);
  const verdict = refuseFirstOperation([entry, ops, out]);
  assert.match(verdict.reason, /cannot exchange units 1 and 2\b/);
});

test("closure creation can exchange after an opaque prefix without executing the bodies", () => {
  const { entry, ops, out } = split(
    "document.foo(); var a = async x => x, b = y => a(y); export { a, b };",
    [0, 2],
    movedReadingEntry
  );
  assert.equal(placement([entry, ops, out]).guarantee, "all-outcomes");
});

test("reading the function value during initialization still depends on the first assignment", () => {
  const { entry, ops, out } = split(
    "document.foo(); var a = async x => x, b = a; export { a, b };",
    [0, 2],
    movedReadingEntry
  );
  const verdict = strictRefusal([entry, ops, out]);
  assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange units 1 and 2\b/);
});

test("a literal array and a closure can exchange after an opaque call", () => {
  const { entry, ops, out } = split(
    'document.foo(); var cursors = ["ns", "nesw", "ew", "nwse"], name = file => file.name; export { cursors, name };',
    [0, 2],
    movedLeaf
  );
  assert.equal(placement([entry, ops, out]).guarantee, "all-outcomes");
});

test("array elements that read a preceding assignment must stay after it", () => {
  const { entry, ops, out } = split(
    "document.foo(); var a = x => x, b = [a]; export { a, b };",
    [0, 2],
    movedReadingEntry
  );
  const verdict = strictRefusal([entry, ops, out]);
  assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange units 1 and 2\b/);
});

test("a minified object and a closure can exchange after an opaque call", () => {
  const { entry, ops, out } = split(
    "document.foo(); var sides = {e: !0, s: !0, n: !0, w: !0}, name = file => file.name; export { sides, name };",
    [0, 2],
    movedLeaf
  );
  assert.equal(placement([entry, ops, out]).guarantee, "all-outcomes");
});

test("an object field cannot move ahead of the assignment it reads", () => {
  const { entry, ops, out } = split(
    "document.foo(); var a = x => x, b = {e: a}; export { a, b };",
    [0, 2],
    movedReadingEntry
  );
  const verdict = strictRefusal([entry, ops, out]);
  assert.match(verdict.allOutcomesFailure?.reason ?? verdict.reason, /cannot exchange units 1 and 2\b/);
});
