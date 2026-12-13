import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";

export function write(name, source) {
  const file = path.join(process.env.TEST_TMPDIR, name);
  writeFileSync(file, source);
  return file;
}

// Own slots avoid inherited setters. Each call creates a fresh pair of linked objects.
export const factory = `
const contextTag = Symbol.for("react.context");
const consumerTag = Symbol.for("react.consumer");
const createContext = function (value) {
  const context = { $$typeof: contextTag, Provider: null, Consumer: null,
    _currentValue: value, _currentValue2: value, _threadCount: 0 };
  context.Provider = context;
  context.Consumer = { $$typeof: consumerTag, _context: context };
  return context;
};`;

// Repeated loads return one mutable object. Each conversion reads the inherited
// marker and exposes that object through a fresh namespace.
write(
  "providers.mjs",
  `
${factory}
const api = { createContext, forwardRef: render => ({ $$typeof: Symbol.for("react.forward_ref"), render }) };
const dom = { flushSync() {} };
const jsx = { jsxs() {} };
export function load() { return api; }
export function loadDom() { return dom; }
export function loadJsx() { return jsx; }
export function interop(value) {
  const ns = {};
  if (!value.__esModule) Object.defineProperty(ns, "default", { value });
  for (const key of Object.getOwnPropertyNames(value)) {
    Object.defineProperty(ns, key, { get: () => value[key] });
  }
  return ns;
}`
);

export function split(label, input, operation, reject = false) {
  const request = write(`${label}.json`, JSON.stringify([{ source: path.basename(input), ...operation }]));
  const out = path.join(process.env.TEST_TMPDIR, label);
  const run = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", "--host-promise", "ecmascript", input, request, out],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(run.error);
  assert.equal(run.status, reject ? 1 : 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  if (reject) {
    const failure = verdict.refusal?.scheduleFailure;
    assert.equal(failure?.obligationCode, "structural_initializer_may_throw_ahead", run.stdout);
    assert.equal(failure.pivotUnit, operation.units.at(-1), run.stdout);
    assert.equal(existsSync(out), false);
  }
  return { verdict, out, emitted: path.join(out, path.basename(input)) };
}
