import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const context = vm.createContext({});
const result = vm.runInContext(
  `
  let lexical = "declarative";
  const constant = "fixed";
  Object.defineProperty(globalThis, "lexical", {value: "property", writable: true, configurable: true});
  globalThis.mutable = "before";
  globalThis.presentUndefined = undefined;
  globalThis.trace = "";
  Object.defineProperty(globalThis, "accessor", {
    get() { return this.trace += "G"; },
    configurable: true,
  });
  const capture = (f) => { try { return String(f()); } catch (e) { return e.name; } };
  const a = capture(() => lexical);
  const b = capture(() => globalThis.lexical);
  const c = capture(() => mutable = "after");
  const d = capture(() => globalThis.mutable);
  const before = trace;
  const first = accessor;
  trace += "T";
  const e = [before, first, typeof accessor, trace].join("|");
  const f = capture(() => typeof missing);
  const g = capture(() => typeof tdz);
  const h = capture(() => constant = "new");
  const i = capture(() => missing);
  const present = capture(() => presentUndefined);
  const j = capture(() => typeof presentUndefined);
  const del = delete globalThis.mutable;
  const k = capture(() => mutable);
  // Resolve the reference before its assignment value deletes the property.
  const l = capture(() => { "use strict"; accessor = (delete globalThis.accessor, "late"); });
  let tdz;
  const original = {};
  globalThis.service = original;
  const saved = service;
  function replace() { return this.service = {}; }
  const replacement = replace.call(globalThis);
  const fresh = service;
  Object.defineProperty(globalThis, "install", {
    set(value) { this.service = value; throw "changed"; },
    configurable: true,
  });
  const next = {};
  let completion = "returned";
  try { install = next; } catch (err) { completion = String(err); }
  const after = service;
  const parent = { inherited: "parent" };
  Object.setPrototypeOf(globalThis, parent);
  const fromParent = inherited;
  inherited = "own";
  const untouched = parent.inherited;
  parent.inherited = "changed";
  const shadow = inherited;
  delete globalThis.inherited;
  const revealed = inherited;
  [a,b,c,d,e,f,g,h,i,present,j,String(del),k,l,
    String(saved === original), String(saved === fresh), String(fresh === replacement),
    fromParent, untouched, shadow, revealed,
    completion, String(fresh === after), String(after === next)];
`,
  context
);
const model = execFileSync(process.env.GLOBAL_ENV_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.equal(result[4], "|G|string|GTG");
assert.deepEqual(Array.from(result).slice(-7, -3), ["parent", "parent", "own", "changed"]);
assert.deepEqual(Array.from(result).slice(-3), ["changed", "false", "true"]);
assert.deepEqual(model, Array.from(result));
