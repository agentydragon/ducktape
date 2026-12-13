import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";

// Both the unsplit and split graphs start with the realm's unmodified intrinsics.
// These promises do not describe the outer Node process.
export const isolatedHost = [
  "--host-promise",
  "ecmascript",
  "--host-promise",
  "typeof-undefined:process",
  "--host-promise",
  "native-object-freeze",
];

// entryGraph first calls this in a fresh realm. On the second observation
// verify each identity before traversing it or invoking the saved intrinsic.
// A getter or a same-named replacement cannot supply the profile.
export function nativeSource(context, previous) {
  function data(owner, key, expected) {
    const descriptor = Object.getOwnPropertyDescriptor(owner, key);
    assert.ok(descriptor && Object.hasOwn(descriptor, "value"), `expected own data property ${key}`);
    if (previous) assert.equal(descriptor.value, expected, `changed intrinsic ${key}`);
    return descriptor.value;
  }
  const root = vm.runInContext("this", context);
  const object = data(root, "Object", previous?.object);
  const fn = data(root, "Function", previous?.fn);
  const objectProto = data(object, "prototype", previous?.objectProto);
  const functionProto = data(fn, "prototype", previous?.functionProto);
  const receiver = data(objectProto, "hasOwnProperty", previous?.receiver);
  const method = data(functionProto, "toString", previous?.method);
  const deployment = {
    version: 1,
    profile: "node-native-source",
    node: process.versions.node,
    callee: "%Function.prototype.toString%",
    receiver: "Object.prototype.hasOwnProperty",
    source: Reflect.apply(method, receiver, []),
  };
  return { object, fn, objectProto, functionProto, receiver, method, deployment };
}

// Evaluate only the entry. All other modules must be reached through its imports.
export async function entryGraph(file, { observe } = {}) {
  const root = path.dirname(file);
  const context = vm.createContext({});
  assert.equal(vm.runInContext("typeof process", context), "undefined");
  const observations = observe?.(context);
  const modules = new Map();
  function load(route) {
    assert(route !== ".." && !route.startsWith("../") && !path.isAbsolute(route), route);
    if (!modules.has(route)) {
      const bytes = readFileSync(path.join(root, route));
      const source = bytes.toString("utf8");
      assert.ok(Buffer.from(source).equals(bytes), route);
      modules.set(route, new vm.SourceTextModule(source, { context, identifier: route }));
    }
    return modules.get(route);
  }
  const entry = load(path.basename(file));
  await entry.link((specifier, parent) => {
    assert(specifier.startsWith("./") || specifier.startsWith("../"), specifier);
    return load(path.posix.join(path.posix.dirname(parent.identifier), specifier));
  });
  await entry.evaluate();
  for (const module of modules.values()) assert.equal(module.status, "evaluated", module.identifier);
  if (observe) assert.deepEqual(observe(context, observations), observations);
  return { api: entry.namespace, modules, observations };
}
