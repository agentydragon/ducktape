import assert from "node:assert/strict";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "opaque_initializer");

function importsOf(file) {
  return parseModule(file)
    .body.filter((stmt) => stmt.type === "ImportDeclaration")
    .map((stmt) => [stmt.source.value, stmt.specifiers.map((spec) => spec.local.name).toSorted()]);
}

test("move a factory call and a getter, preserving order, receiver, and object identity", () => {
  const sourceFile = path.join(fixture, "entry.mjs");
  const source = readFileSync(sourceFile, "utf8");
  const host = path.join(fixture, "host.mjs");
  const { out, verdict } = runSelectorSpec({
    source,
    entryImports: ["token"],
    owners: [
      { name: "seed", bindings: ["seed"] },
      { name: "token", bindings: ["token", "current"], imports: ["seed"] },
    ],
    entryImports: ["token"],
    importOrder: ["seed", "token"],
    host: {},
    mode: "placement_only",
  });
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/seed.mjs", "main/token.mjs"]);

  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(importsOf(entry), [["./main/token.mjs", ["current", "token"]]]);
  assert.deepEqual(importsOf(path.join(out, "main/token.mjs")), [["./seed.mjs", ["seed"]]]);
  const original = observeModule(sourceFile, host);
  assert.deepEqual(original, {
    output: "read make true\ncall make true 7\nread current true\nsame object true\n",
    exports: { result: true },
  });
  assert.deepEqual(observeModule(entry, host), original);
});

test("refuse to evaluate the getter before the factory and publish no files", () => {
  const { out, verdict } = runSelectorSpec({
    source: readFileSync(path.join(fixture, "entry.mjs"), "utf8"),
    owners: [{ name: "worker", bindings: ["current"] }],
    host: {},
    mode: "placement_only",
    expectedExit: 1,
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
});

test("allow a deferred write co-located with its binding and reject a cross-module write", () => {
  const source = "const n = 7; const value = factory(() => n++); export const result = value;";
  const { entry, out } = runSelectorSpec({
    source,
    owners: [{ name: "worker", bindings: ["n", "value"] }],
    host: {},
    mode: "placement_only",
  });
  const emitted = path.join(out, "entry.mjs");
  const host = path.join(path.dirname(entry), "factory.mjs");
  writeFileSync(host, "globalThis.factory = callback => { try { callback(); } catch (error) { return error.name; } };");
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "", exports: { result: "TypeError" } });
  assert.deepEqual(observeModule(emitted, host), original);
  const refused = runSelectorSpec({
    source,
    owners: [
      { name: "seed", bindings: ["n"] },
      { name: "worker", bindings: ["value"], imports: ["seed"] },
    ],
    host: {},
    mode: "placement_only",
    expectedExit: 1,
  });
  assert.match(refused.verdict.reason, /assignment to imported binding n/);
});

test("refuse opaque initializers requiring the original module context", () => {
  const { verdict } = runSelectorSpec({
    source: "const value = factory(import.meta.url); export const result = value;",
    owners: [{ name: "worker", bindings: ["value"] }],
    host: {},
    expectedExit: 1,
  });
  assert.match(verdict.reason, /import\.meta/);
});

test("refuse direct eval in a factory argument before checking the move", () => {
  const { verdict } = runSelectorSpec({
    source: 'const value = factory(eval("x")); export const result = value;',
    owners: [{ name: "worker", bindings: ["value"] }],
    host: {},
    expectedExit: 1,
  });
  assert.match(verdict.reason, /direct `eval`/);
});
