import assert from "node:assert/strict";
import { test } from "node:test";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

function refuse(source, bindings, { imports = [], files = {}, reason } = {}) {
  const { verdict } = runSelectorSpec({
    source,
    files,
    owners: [{ name: "worker", bindings, imports }],
    expectedExit: 1,
  });
  if (reason) assert.match(verdict.reason, reason);
  else assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  return verdict;
}

test("refuse an initializer that reads a cell an earlier effect writes", () => {
  const verdict = refuse(
    "let shared = 1; function bump() { shared = 2; } bump(); const table = [shared]; export { table };",
    ["shared", "bump", "table"]
  );
  assert.equal(verdict.status, "rejected");
});

test("refuse an initializer whose crossed unit writes the binding it reads", () => {
  refuse("var shared = 1; shared = 2; const index = { shared: shared }; export { index, shared };", ["index"], {
    imports: [{ chunk: "main" }],
  });
});

test("refuse an initializer that reads a binding in its TDZ", () => {
  refuse(
    '!(function () { globalThis.seen = "prologue"; })(); const table = [1]; const index = { table: table }; export { index, table };',
    ["index"],
    { imports: [{ chunk: "main" }] }
  );
});

test("refuse to initialize a binding that an earlier effect reads in its TDZ", () => {
  refuse(
    '!(function () { try { console.log(table.length); } catch (error) { console.log("before table"); } })(); const table = [1, 2]; export { table };',
    ["table"]
  );
});

test("refuse to initialize a binding captured by an earlier opaque effect", () => {
  refuse("register(() => table.length); const table = [1, 2]; export { table };", ["table"]);
});

test("refuse to initialize a binding a hoisted function reads before it runs", () => {
  refuse("function peek() { return table.length; } console.log(peek()); const table = [1, 2]; export { table };", [
    "table",
  ]);
});

test("refuse to initialize a binding whose hoisted observers a crossed unit hands to the host", () => {
  refuse(
    "globalThis.hook = peek; const table = [1, 2]; function peek() { return table.length; } function echo() { return peek.length; } export { table };",
    ["peek", "table", "echo"]
  );
});

test("a static field cannot run before the external binding it reads", () => {
  refuse("const flag = true; class Box { static enabled = flag; } export { Box, flag };", ["Box"], {
    imports: [{ chunk: "main" }],
  });
});

test("refuse an object literal key with an isolated surrogate before the move check", () => {
  const verdict = refuse(
    '!(function () { globalThis.seen = "prologue"; })(); const record = { "\\uD800": 1 }; export { record };',
    ["record"],
    { reason: /string literal differs from its annotation/ }
  );
  assert.equal(verdict.status, "rejected");
});

test("refuse a move that would change which uncaught exception escapes", () => {
  refuse("const first = first; const second = second; export const result = second;", ["second"]);
});

function hoistedReaders(effect) {
  return [
    "function read() { return dispatch(); }",
    effect,
    "const table = { value: 12 };",
    "function dispatch() { return lookup(); }",
    'function lookup() { return table["value"]; }',
    "console.log(read());",
  ].join("\n");
}

for (const [label, effect] of [
  ["called", "read();"],
  ["handed to the host", "register(read);"],
  ["stored on a host object", "globalThis.exposed = read;"],
]) {
  test(`refuse the table move when its transitive reader is ${label}`, () => {
    refuse(hoistedReaders(effect), ["read", "table", "dispatch", "lookup"]);
  });
}
