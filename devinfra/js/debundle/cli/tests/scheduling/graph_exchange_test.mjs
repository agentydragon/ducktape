import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

function check(source, owners, options = {}) {
  return runSelectorSpec({ source, owners, ...options });
}

const scalar = "const scale = 3;";
const array = "const values = [2, 4];";
const result = "export const total = values[0] * scale;";

for (const [first, second, moved] of [
  [array, scalar, "scale"],
  [scalar, array, "values"],
]) {
  test(`exchange independent initializers: move ${moved}`, () => {
    const source = [first, second, result].join("\n");
    const { entry, out, verdict } = check(source, [{ name: "moved", bindings: [moved] }]);
    assert.equal(verdict.guarantee, "all_outcomes");
    const original = observeModule(entry);
    assert.deepEqual(original, { exports: { total: 6 }, output: "" });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}

test("a selector owner cannot move an array without the scalar it reads", () => {
  const source = [scalar, "const values = [scale, 4];", result].join("\n");
  const { out, verdict } = check(source, [{ name: "values", bindings: ["values"] }], { expectedExit: 1 });
  assert.match(verdict.reason, /entry\.mjs/);
  assert.equal(verdict.status, "rejected");
  assert.equal(existsSync(out), false);
});

test("a scalar and an independent offset move while the array stays in the entry", () => {
  const source = [
    scalar,
    "const offset = 5;",
    "const values = [scale, 4];",
    "export const total = values[0] * scale + values[1] * offset;",
  ].join("\n");
  const { entry, out, verdict } = check(source, [{ name: "offset", bindings: ["offset"] }]);
  assert.equal(verdict.guarantee, "all_outcomes");
  const original = observeModule(entry);
  assert.deepEqual(original, { exports: { total: 29 }, output: "" });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("a dependent array is refused when its provider has no owner import", () => {
  const source = [
    scalar,
    "const offset = 5;",
    "const values = [scale, 4];",
    "export const total = values[0] * scale + values[1] * offset;",
  ].join("\n");
  const { verdict } = check(source, [{ name: "values", bindings: ["values"] }], { expectedExit: 1 });
  assert.match(verdict.reason, /entry\.mjs/);
});

test("a selector owner can import an explicit provider chunk", () => {
  const source =
    'import { scale } from "./base.mjs";\nconst values = [scale, 4];\nexport const total = values[0] * scale;';
  const { entry, out, verdict } = check(
    source,
    [{ name: "values", bindings: ["values"], imports: [{ chunk: "base" }] }],
    {
      files: { "base.mjs": "export const scale = 3;\n" },
      chunks: [{ name: "base", file: "base.mjs" }],
      entryChunkImports: ["base"],
    }
  );
  assert.equal(verdict.guarantee, "all_outcomes");
  const original = observeModule(entry);
  assert.deepEqual(original, { exports: { total: 9 }, output: "" });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});
