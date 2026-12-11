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
    getterThrowPropagated,
    targetIsTypeError && keyCoercions === 0,
  );`;

const node = [];
vm.runInNewContext(source, { console: { log: (...args) => node.push(args.map(String).join(" ")) } });
const work = mkdtempSync(path.join(process.env.TEST_TMPDIR ?? os.tmpdir(), "reflect_get_"));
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
try {
  assert.equal(model.end, "normal", JSON.stringify(model));
  assert.equal(model.detail, "");
  assert.equal(model.world, "");
  assert.equal(model.left, 0);
  assert.equal(model.hostLeft, 0);
  assert.deepEqual(model.out, node, JSON.stringify(model));
  assert.deepEqual(node, ["true true true true true true true"]);
} finally {
  rmSync(work, { recursive: true, force: true });
}
