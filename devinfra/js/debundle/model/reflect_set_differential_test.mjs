import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import vm from "node:vm";
import { dump } from "../estree/acorn/parser.mjs";

const source = `"use strict";
  const target = { answer: 1 };
  const defaultResult = Reflect.set(target, "answer", 2);
  const receiver = {};
  const explicitResult = Reflect.set(target, "answer", 3, receiver);
  const setterReceiver = {};
  let setterCalled = false;
  const setterTarget = Object.create({ set item(value) {
    setterCalled = this === setterReceiver && value === "ok";
  } });
  const setterResult = Reflect.set(setterTarget, "item", "ok", setterReceiver);
  const getterOnly = { get fixed() { return 1; } };
  const rejected = Reflect.set(getterOnly, "fixed", 2);
  const explicitUndefined = Reflect.set({ fixed: 1 }, "fixed", 2, undefined);
  let proxySetCalls = 0;
  const rejectingProxy = new Proxy({}, { set() { proxySetCalls++; return false; } });
  const proxyRejected = Reflect.set(rejectingProxy, "fixed", 2);
  const proxyCallsAfterReflect = proxySetCalls;
  let strictProxyRejected = false;
  try { rejectingProxy.fixed = 2; }
  catch (error) { strictProxyRejected = typeof error === "object"; }
  const proxyCallsAfterStrictAssignment = proxySetCalls;
  const sentinel = "Reflect.set setter sentinel";
  const throwingTarget = { set failure(value) { throw sentinel; } };
  let setterThrowPropagated = false;
  try { Reflect.set(throwingTarget, "failure", 1); }
  catch (error) { setterThrowPropagated = error === sentinel; }
  let keyCoercions = 0;
  const key = { toString() { keyCoercions++; throw "key converted"; } };
  let targetIsTypeError = false;
  try { Reflect.set(1, key, 2); }
  catch (error) { targetIsTypeError = typeof error === "object"; }
  const record = { writable: 0, set accessor(value) { throw "receiver setter"; } };
  const receiverProxy = new Proxy(record, {
    get getOwnPropertyDescriptor() {
      Object.defineProperty(record, "fixed", { value: 1, writable: false });
      return undefined;
    },
    get defineProperty() { throw sentinel; }
  });
  // Neither an inherited setter nor a rejection should inspect the receiver.
  const guardedReceiver = new Proxy({}, {
    get getOwnPropertyDescriptor() { throw sentinel; }
  });
  let setterThis;
  const inherited = Object.create({ set item(value) { setterThis = this; } });
  console.log(Reflect.set(inherited, "item", 2, guardedReceiver), setterThis === guardedReceiver,
    Reflect.set(getterOnly, "fixed", 2, guardedReceiver));
  console.log(Reflect.set({}, "fixed", 2, receiverProxy), Reflect.set({}, "accessor", 2, receiverProxy));
  try { Reflect.set({}, "writable", 2, receiverProxy); }
  catch (error) { console.log(error === sentinel); }

  // The receiver's own lookup chooses the descriptor before the defineProperty
  // getter runs. The forwarded definition sees the getter's changes.
  function forward(label, inner, mutate) {
    const base = Object.create({ x: 0 });
    let calls = 0;
    const proxy = new Proxy(inner, {
      get defineProperty() {
        calls++;
        return mutate(inner);
      }
    });
    let result;
    try { result = Reflect.set(base, "x", 2, proxy); }
    catch (error) { if (error !== sentinel) throw error; result = "threw"; }
    const desc = Object.getOwnPropertyDescriptor(inner, "x");
    if (desc === undefined) console.log(label, result, calls, base.x, "absent");
    else console.log(label, result, calls, base.x, inner.x,
      desc.writable, desc.enumerable, desc.configurable);
  }
  forward("delete", { x: 1 }, obj => { delete obj.x; });
  forward("create", {}, obj => {
    Object.defineProperty(obj, "x", { value: 1, configurable: true });
    return null;
  });
  // Still writable, but a full creation descriptor cannot make it configurable.
  function lock(obj) { Object.defineProperty(obj, "x", { value: 1, writable: true }); }
  forward("locked", {}, lock);
  forward("nonextensible", {}, obj => { Reflect.preventExtensions(obj); });
  forward("throw", { x: 1 }, obj => { delete obj.x; throw sentinel; });

  const locked = {};
  const strictReceiver = new Proxy(locked, { get defineProperty() { lock(locked); } });
  try { strictReceiver.x = 2; }
  catch (error) { console.log("strict", typeof error, locked.x); }

  console.log(
    defaultResult && target.answer === 2,
    explicitResult && target.answer === 2 && receiver.answer === 3,
    setterResult && setterCalled,
    rejected === false,
    explicitUndefined === false,
    proxyRejected === false,
    proxyCallsAfterReflect === 1,
    strictProxyRejected,
    proxyCallsAfterStrictAssignment === 2,
    setterThrowPropagated,
    targetIsTypeError && keyCoercions === 0,
  );`;

const node = [];
vm.runInNewContext(source, { console: { log: (...args) => node.push(args.map(String).join(" ")) } });
assert.equal(
  vm.runInNewContext(`"use strict";
  const target = new Proxy({}, { set() { return false; } });
  try { target.fixed = 2; false; }
  catch (error) { error instanceof TypeError; }`),
  true
);

function evaluateModel(program) {
  const work = mkdtempSync(path.join(process.env.TEST_TMPDIR ?? os.tmpdir(), "reflect_set_"));
  try {
    const astFile = path.join(work, "source.jsonl");
    writeFileSync(astFile, JSON.stringify(dump(program, { includeOpaqueCaptures: true })) + "\n");
    return JSON.parse(execFileSync(process.env.COREJS, ["--ast", astFile], { encoding: "utf8" }));
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

assert.deepEqual(node, [
  "true true false",
  "false false",
  "true",
  "delete true 1 0 2 false false false",
  "create true 1 0 2 true true true",
  "locked false 1 0 1 true false false",
  "nonextensible false 1 0 absent",
  "throw threw 1 0 absent",
  "strict object 1",
  "true true true true true true true true true true true",
]);
const model = evaluateModel(source);
assert.equal(model.end, "normal", JSON.stringify(model));
assert.equal(model.detail, "");
assert.equal(model.world, "");
assert.equal(model.left, 0);
assert.equal(model.hostLeft, 0);
assert.deepEqual(model.out, node, JSON.stringify(model));

// Custom traps must never be mistaken for default forwarding.
for (const trap of ["getOwnPropertyDescriptor", "defineProperty"]) {
  const custom = `"use strict";
    const receiver = new Proxy({}, { ${trap}() { throw "called"; } });
    Reflect.set({}, "x", 2, receiver);`;
  assert.throws(
    () => vm.runInNewContext(custom),
    (error) => error === "called"
  );
  const stopped = evaluateModel(custom);
  assert.equal(stopped.end, "unknown");
  assert.equal(stopped.detail, `unsupported Proxy ${trap} trap`);
}
