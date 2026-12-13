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
  return { node, model: evaluateModel(source) };
}

function evaluateModel(source) {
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
    return JSON.parse(execFileSync(process.env.COREJS, ["--ast", astFile], { encoding: "utf8" }));
  } finally {
    rmSync(work, { recursive: true, force: true });
  }
}

function checkReads(source, expected) {
  const { node, model } = evaluate(source);
  assert.deepEqual(node, expected);
  assert.equal(model.end, "normal", JSON.stringify(model));
  assert.equal(model.detail, "");
  assert.equal(model.world, "");
  assert.equal(model.left, 0);
  assert.equal(model.hostLeft, 0);
  assert.deepEqual(model.out, node, JSON.stringify(model));
}

checkReads(source, ["true true true true true true true true"]);

// Lock the property inside the trap: the invariant must use the new descriptor.
function lockedRead(fixed, returned) {
  return `"use strict";
     const target = { answer: ${fixed} };
     const wrapper = new Proxy(target, {
       get(object) {
         Object.defineProperty(object, "answer", { configurable: false, writable: false });
         return ${returned};
       }
     });
     console.log(wrapper.answer);`;
}

checkReads(lockedRead("0 / 0", "0 / 0"), ["NaN"]);
for (const [fixed, returned] of [
  ["-0", "0"],
  ["0", "-0"],
  ["Reflect", "0"],
  ["0", "Reflect"],
]) {
  const program = lockedRead(fixed, returned);
  assert.throws(() => vm.runInNewContext(program), { name: "TypeError" });
  const model = evaluateModel(program);
  assert.equal(model.end, "throw", JSON.stringify(model));
  assert.equal(model.detail, "TypeError");
  assert.equal(model.world, "");
}

// A missing or null trap forwards the original receiver. GetMethod instead
// reads "get" with the handler as receiver, then invokes the trap on it.
for (const body of [
  `const proto = new Proxy({}, { get(target, key, owner) { return owner; } });
   const wrapper = new Proxy(Object.create(proto), {});
   console.log(wrapper.answer === wrapper);`,
  `const proto = new Proxy({}, { get(target, key, owner) { return owner; } });
   const wrapper = new Proxy(Object.create(proto), { get: null });
   console.log(Reflect.get(wrapper, "answer", receiver) === receiver);`,
  `let lookups = 0;
   const handler = Object.create(new Proxy({}, {
     get(target, key, owner) {
       lookups++;
       if (key !== "get" || owner !== handler) throw "wrong handler lookup";
       return function (target, key, actual) {
         return this === handler && key === "answer" && actual === receiver;
       };
     },
   }));
   console.log(Reflect.get(new Proxy({}, handler), "answer", receiver) && lookups === 1);`,
]) {
  checkReads(`"use strict"; const receiver = {}; ${body}`, ["true"]);
}

checkReads(
  `"use strict";
   const outer = {};
   const inner = {};
   const sentinel = {};
   const target = Object.create({
     get answer() {
       console.log("enter", this === outer);
       try { Reflect.get(wrapper, "fail", inner); }
       catch (error) { console.log("resume", error === sentinel, this === outer); }
       return this;
     },
     get fail() {
       console.log("nested", this === inner);
       throw sentinel;
     }
   });
   const wrapper = new Proxy(target, {});
   console.log("return", Reflect.get(wrapper, "answer", outer) === outer);`,
  ["enter true", "nested true", "resume true true", "return true"]
);

checkReads(
  `"use strict";
   const target = {};
   const receiver = {};
   const handler = new Proxy({}, {
     get(inner, key, owner) {
       console.log("lookup", key, owner === handler);
       return function (object, name, actual) {
         console.log("trap", this === handler, object === target, name, actual === receiver);
         return 42;
       };
     },
   });
   const wrapper = new Proxy(target, handler);
   console.log("constructed");
   console.log(Reflect.get(wrapper, "answer", receiver));`,
  ["constructed", "lookup get true", "trap true true answer true", "42"]
);

for (const trap of ['throw "lookup";', 'return function () { throw "call"; };']) {
  checkReads(
    `"use strict";
     const handler = new Proxy({}, { get() { ${trap} } });
     const wrapper = new Proxy({ answer: 42 }, handler);
     try { console.log(wrapper.answer); } catch (error) { console.log(error); }`,
    [trap.startsWith("throw") ? "lookup" : "call"]
  );
}

checkReads(
  `"use strict";
   const target = new Proxy({ answer: 42, get self() { return this; } }, {});
   const outer = new Proxy(target, {});
   const receiver = {};
   console.log(outer.answer, outer.self === outer, Reflect.get(outer, "self", receiver) === receiver);`,
  ["42 true true"]
);

// Descriptor lookup runs after the outer trap, before checking the invariant.
checkReads(
  `"use strict";
   const target = { answer: 1 };
   const handler = {
     get getOwnPropertyDescriptor() {
       console.log("lookup", this === handler);
       Object.defineProperty(target, "answer", { writable: false, configurable: false });
       return null;
     }
   };
   const inner = new Proxy(target, handler);
   const outer = new Proxy(inner, { get() { console.log("trap"); return 2; } });
   try { console.log(outer.answer); } catch (error) { console.log("rejected", typeof error); }`,
  ["trap", "lookup true", "rejected object"]
);

checkReads(
  `"use strict";
   const sentinel = {};
   const inner = new Proxy({ get answer() { throw "getter"; } }, {});
   const outer = new Proxy(inner, { get() { return 42; } });
   console.log(outer.answer);
   const throwing = new Proxy({}, { get getOwnPropertyDescriptor() { throw sentinel; } });
   try { console.log(new Proxy(throwing, { get() { return 1; } }).answer); }
   catch (error) { console.log(error === sentinel); }`,
  ["42", "true"]
);

const nestedTarget = evaluate(`"use strict";
  const target = new Proxy({}, { getOwnPropertyDescriptor() { return undefined; } });
  console.log(new Proxy(target, { get() { console.log("trap"); return 42; } }).answer);`);
assert.deepEqual(nestedTarget.node, ["trap", "42"]);
assert.deepEqual(nestedTarget.model.out, ["trap"]);
assert.equal(nestedTarget.model.end, "unknown");
assert.equal(nestedTarget.model.detail, "unsupported Proxy getOwnPropertyDescriptor trap");

const tooDeep = evaluate(`"use strict";
  const target = new Proxy(new Proxy({ answer: 42 }, {}), {});
  console.log(new Proxy(target, {}).answer);`);
assert.deepEqual(tooDeep.node, ["42"]);
assert.equal(tooDeep.model.end, "unknown");
assert.equal(tooDeep.model.detail, "unsupported Proxy internal method");

const callableTarget = evaluate(`"use strict";
  const target = new Proxy(function () {}, {});
  console.log(typeof new Proxy(target, {}));`);
assert.deepEqual(callableTarget.node, ["function"]);
assert.equal(callableTarget.model.end, "unknown");
assert.equal(callableTarget.model.detail, "unsupported callable Proxy target");
