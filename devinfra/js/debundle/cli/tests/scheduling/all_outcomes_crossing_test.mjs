import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";

import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

// Move `const moved = "marker"` ahead of one retained unit that completes
// normally. `CoreJS.IndepSwap.Indep.swap` proves all-outcomes for such an
// exchange when both units complete or exhaust their bound and neither reads
// what the other writes.

function split(source, statements, { expectedExit = 0, host } = {}) {
  const sourceMatches = statements.map((statement) => {
    const declaration = statement.match(/^\s*(?:const|let|var|class|function)\s+([\w$]+)/);
    const bindings = declaration ? [declaration[1]] : [];
    bindings.push(...[...statement.matchAll(/,\s*([\w$]+)\s*=/g)].map((match) => match[1]));
    return { match: statement, bindings, ...(bindings.length ? {} : { claimStatement: true }) };
  });
  return runSelectorSpec({
    source,
    owners: [{ name: "moved", sourceMatches }],
    host,
    mode: "equivalence_only",
    expectedExit,
  });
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
    const { entry, out } = split(source, ['const moved = "marker";']);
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
    const statements = units.includes(0) ? ["function make() { return 1; }", marker] : [marker];
    const { entry, out, verdict } = split(source, statements);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/moved.mjs"]);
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
    const statements = units.includes(0)
      ? ["function make() { return 1; }", "let count = 0;", "count = 2;", marker]
      : [marker];
    const { entry, out, verdict } = split(source, statements);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/moved.mjs"]);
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
    const { entry, out, verdict } = split(source, ["function make() { return 1; }", `const alias = ${read};`, marker]);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/moved.mjs"]);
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
    const { entry, out, verdict } = split(source, ["function make() { return 1; }", "const alias = make;", marker]);
    const original = observeAlias(entry);
    assert.deepEqual(original, { exports: { retained: 1, moved: "marker", same: true, value: 1 }, output: "" });
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/moved.mjs"]);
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
  const source = program(savedCall, marker);
  const statements = [
    "function make() { return 1; }",
    "function replace() { make = () => moved; }",
    'if (typeof replaceFactory !== "undefined") replace();',
    "const alias = make;",
    marker,
  ];
  const { entry, out, verdict } = split(source, statements, { expectedExit: 1 });
  const reordered = split(program(marker, savedCall), statements).entry;
  assert.deepEqual(observeAlias(entry), observeAlias(reordered));
  const replace = path.join(path.dirname(entry), "replace.mjs");
  writeFileSync(replace, "globalThis.replaceFactory = true;");
  assert.deepEqual(observeAlias(entry, replace), { output: "", error: "ReferenceError" });
  assert.deepEqual(observeAlias(reordered, replace), {
    exports: { retained: "marker", moved: "marker", same: true, value: "marker" },
    output: "",
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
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
  const source = program(call, marker);
  const statements = [
    "function make() { return 1; }",
    "const alias = make;",
    "function setFactory(next) { make = next; }",
    'if (typeof replaceFactory !== "undefined") setFactory(() => moved);',
    marker,
  ];
  const { entry, out, verdict } = split(source, statements, { expectedExit: 1 });
  // The proposed order is a separate Node control, never published by the CLI.
  const reordered = split(program(marker, call), statements).entry;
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
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

for (const [name, body, error] of [
  ["reads the marker", "return moved;", "ReferenceError"],
  ["throws before initialization", "throw new Error();", "Error"],
]) {
  test(`refuse to advance the marker when the callee ${name}`, () => {
    const source = [`function make() { ${body} }`, call, marker, publish].join("\n");
    const { entry, verdict } = split(source, [marker], { expectedExit: 1 });
    assert.deepEqual(observeModule(entry), { output: "", error });
    assert.notEqual(verdict.guarantee, "all_outcomes");
  });
}

test("a replaced callee cannot use the hoisted function's return proof", () => {
  const source = ["function make() { return 1; }", "make = () => moved;", call, marker, publish].join("\n");
  const { entry, verdict } = split(source, [marker], { expectedExit: 1 });
  assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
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
  const { entry, verdict } = split(
    source,
    ["function make() { return 1; }", 'if (typeof replaceFactory !== "undefined") make = () => moved;', marker],
    { expectedExit: 1 }
  );
  assert.deepEqual(observeModule(entry), { exports: { retained: 1, moved: "marker" }, output: "" });
  const replace = path.join(path.dirname(entry), "replace.mjs");
  writeFileSync(replace, "globalThis.replaceFactory = true;");
  assert.deepEqual(observeModule(entry, replace), { output: "", error: "ReferenceError" });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("a moved initializer cannot cross a write to a binding it reads", () => {
  const source = "let base = 1;\nbase = 2;\nconst moved = base;\nexport { moved };\n";
  const { verdict } = split(source, ["const moved = base;"], { expectedExit: 1 });
  assert.equal(verdict.status, "rejected");
});

test("closure creation can exchange after an opaque prefix without executing the bodies", () => {
  const { verdict } = split("document.foo(); var a = async x => x, b = y => a(y); export { a, b };", [
    "document.foo();",
    "var a = async x => x, b = y => a(y);",
  ]);
  assert.equal(verdict.guarantee, "all_outcomes");
});

test("reading the function value during initialization still depends on the first assignment", () => {
  const { verdict } = split(
    "document.foo(); var a = async x => x, b = a; export { a, b };",
    ["var a = async x => x, b = a;"],
    { expectedExit: 1 }
  );
  assert.match(verdict.reason, /a/);
});

test("a literal array and a closure can exchange after an opaque call", () => {
  const { verdict } = split(
    'document.foo(); var cursors = ["ns", "nesw", "ew", "nwse"], name = file => file.name; export { cursors, name };',
    ["document.foo();", 'var cursors = ["ns", "nesw", "ew", "nwse"], name = file => file.name;']
  );
  assert.equal(verdict.guarantee, "all_outcomes");
});

test("array elements that read a preceding assignment must stay after it", () => {
  const { verdict } = split("document.foo(); var a = x => x, b = [a]; export { a, b };", ["var a = x => x, b = [a];"], {
    expectedExit: 1,
  });
  assert.match(verdict.reason, /a/);
});

test("a minified object and a closure can exchange after an opaque call", () => {
  const { verdict } = split(
    "document.foo(); var sides = {e: !0, s: !0, n: !0, w: !0}, name = file => file.name; export { sides, name };",
    ["document.foo();", "var sides = {e: !0, s: !0, n: !0, w: !0}, name = file => file.name;"]
  );
  assert.equal(verdict.guarantee, "all_outcomes");
});

test("an object field cannot move ahead of the assignment it reads", () => {
  const { verdict } = split(
    "document.foo(); var a = x => x, b = {e: a}; export { a, b };",
    ["var a = x => x, b = {e: a};"],
    {
      expectedExit: 1,
    }
  );
  assert.match(verdict.reason, /a/);
});
