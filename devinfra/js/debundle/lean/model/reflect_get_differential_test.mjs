import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import vm from "node:vm";
import { dump } from "../frontend/parser.mjs";

const source = `"use strict";
  const inherited = Object.create({ get self() { return this; } });
  const receiver = { tag: 1 };
  const proxyPrototype = new Proxy({}, { get(target, key, receiver) { return receiver; } });
  const targetWithProxyPrototype = Object.create(proxyPrototype);
  const shadowingProxy = new Proxy({}, { get() { return 42; } });
  const shadowingTarget = { __proto__: shadowingProxy, answer: 7 };
  const sentinel = "Reflect.get getter sentinel";
  const throwingTarget = { get fail() { throw sentinel; } };
  let getterThrowPropagated = false;
  try { Reflect.get(throwingTarget, "fail"); }
  catch (error) { getterThrowPropagated = error === sentinel; }
  let keyCoercions = 0;
  const key = { toString() { keyCoercions++; throw "key converted"; } };
  let targetIsTypeError = false;
  try { Reflect.get(1, key); }
  catch (error) { targetIsTypeError = typeof error === "object"; }
  console.log(
    Reflect.get(inherited, "self") === inherited,
    Reflect.get(inherited, "self", receiver) === receiver,
    Reflect.get(inherited, "self", undefined) === undefined,
    Reflect.get(targetWithProxyPrototype, "missing", receiver) === receiver,
    Reflect.get(shadowingTarget, "answer") === 7,
    new Proxy(shadowingTarget, {}).answer === 7,
    getterThrowPropagated,
    targetIsTypeError && keyCoercions === 0,
  );`;

function evaluate(source) {
  const node = [];
  vm.runInNewContext(source, { console: { log: (...args) => node.push(args.map(String).join(" ")) } });
  const work = mkdtempSync(path.join(process.env.TEST_TMPDIR ?? os.tmpdir(), "reflect_get_"));
  try {
    const astFile = path.join(work, "source.jsonl");
    writeFileSync(
      astFile,
      JSON.stringify({
        ...dump(source, { includeOpaqueCaptures: true }),
        hostBindings: ["Reflect", "Proxy"],
        hostMembers: [["Reflect", "get"]],
      }) + "\n"
    );
    const model = JSON.parse(execFileSync(process.env.COREJS, ["--ast", astFile], { encoding: "utf8" }));
    return { node, model };
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

const { node, model } = evaluate(source);
assert.equal(model.end, "normal", JSON.stringify(model));
assert.equal(model.detail, "");
assert.equal(model.world, "");
assert.equal(model.left, 0);
assert.equal(model.hostLeft, 0);
assert.deepEqual(model.out, node, JSON.stringify(model));
assert.deepEqual(node, ["true true true true true true true true"]);

// A second Proxy on either prototype chain currently stops the model.
// When both reads dispatch recursively, compare their normal outputs above.
for (const body of [
  `const proto = new Proxy({}, { get(target, key, owner) { return owner; } });
   const wrapper = new Proxy(Object.create(proto), { get: null });
   console.log(Reflect.get(wrapper, "answer", receiver) === receiver);`,
  `const handler = Object.create(new Proxy({}, {
     get(target, key, owner) {
       if (key !== "get" || owner !== handler) throw "wrong handler lookup";
       return function (target, key, actual) {
         return this === handler && key === "answer" && actual === receiver;
       };
     },
   }));
   console.log(Reflect.get(new Proxy({}, handler), "answer", receiver));`,
]) {
  const nested = evaluate(`"use strict"; const receiver = {}; ${body}`);
  assert.deepEqual(nested.node, ["true"]);
  assert.equal(nested.model.end, "unknown", JSON.stringify(nested.model));
  assert.equal(nested.model.detail, "unsupported Proxy property operation");
}
