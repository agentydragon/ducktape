import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import vm from "node:vm";
import { dump } from "../frontend/parser.mjs";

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
  console.log(Reflect.set({}, "fixed", 2, receiverProxy), Reflect.set({}, "accessor", 2, receiverProxy));
  try { Reflect.set({}, "writable", 2, receiverProxy); }
  catch (error) { console.log(error === sentinel); }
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
const work = mkdtempSync(path.join(process.env.TEST_TMPDIR ?? os.tmpdir(), "reflect_set_"));
const astFile = path.join(work, "source.jsonl");
writeFileSync(
  astFile,
  JSON.stringify({
    ...dump(source, { includeOpaqueCaptures: true }),
    hostBindings: ["Reflect"],
    hostMembers: [["Reflect", "set"]],
  }) + "\n"
);
try {
  const model = JSON.parse(execFileSync(process.env.COREJS, ["--ast", astFile], { encoding: "utf8" }));
  assert.equal(model.end, "normal", JSON.stringify(model));
  assert.equal(model.detail, "");
  assert.equal(model.world, "");
  assert.equal(model.left, 0);
  assert.equal(model.hostLeft, 0);
  assert.deepEqual(model.out, node, JSON.stringify(model));
  assert.deepEqual(node, ["false false", "true", "true true true true true true true true true true true"]);
} finally {
  rmSync(work, { recursive: true, force: true });
}
