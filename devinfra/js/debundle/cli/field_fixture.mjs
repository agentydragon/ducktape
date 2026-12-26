import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { standardBuiltins } from "./check_move.mjs";

const tmp = process.env.TEST_TMPDIR;
export function write(name, source) {
  const file = path.join(tmp, name);
  writeFileSync(file, source);
  return file;
}

export function writeProvider({ callee = "define", assigned = "value", opaque = false } = {}) {
  write(
    "helper.mjs",
    `
    ${opaque ? 'import { initialize } from "./dependency.mjs";' : ""}
    const define = Object.defineProperty;
    const writeField = (target, key, value) => key in target
      ? ${callee}(target, key, { value, writable: true, enumerable: true, configurable: true })
      : target[key] = ${assigned};
    ${
      opaque
        ? `const shim = initialize();
    const factory = () => ({});
    const forward = (target, key, desc) => define(target, key, desc);`
        : ""
    }
    const publicField = (target, key, value) => (writeField(target, key, value), value);
    export { publicField as field };
  `
  );
}

// The Lean runner, Operations and Node all load the same entry.
const entry = path.join(tmp, "entry.mjs");
export function program(...statements) {
  writeFileSync(entry, ['import { field } from "./helper.mjs";', ...statements].join("\n"));
  return entry;
}

export function checkField(mode) {
  const run = spawnSync(process.env.FIELD_HELPER_TEST, [tmp, "helper.mjs", mode], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 0, `${mode}: ${run.stdout}${run.stderr}`);
}

export function split(name, units, status) {
  const request = write(
    name + ".json",
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "cache.mjs",
        units,
        importOrder: ["helper.mjs"],
        imports: { "entry.mjs": ["helper.mjs", "cache.mjs"] },
      },
    ])
  );
  const out = path.join(tmp, name);
  const run = spawnSync(process.env.DEBUNDLE, ["--placement-only", ...standardBuiltins, entry, request, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, status, `${name}: ${run.stdout}${run.stderr}`);
  assert.equal(existsSync(out), status === 0);
  if (status === 0) assert.ok(existsSync(path.join(out, "cache.mjs")));
  return { verdict: JSON.parse(run.stdout), emitted: path.join(out, "entry.mjs") };
}

export const inherited = 'Object.defineProperty(Function.prototype, "boundsCache", { configurable: true, value: 0 });';

export function reenter(name, callback) {
  return write(
    name + ".mjs",
    `
    ${inherited}
    const define = Object.defineProperty;
    Object.defineProperty = function (target, key, descriptor) {
      if (key === "boundsCache" && descriptor.value instanceof WeakMap) {
        ${callback}
      }
      return define(target, key, descriptor);
    };
  `
  );
}
