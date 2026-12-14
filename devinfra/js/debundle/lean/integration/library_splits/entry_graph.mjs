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

// Check the constructor, not WeakMap.prototype. Symbol.toStringTag is
// inherited from neither of the two initial prototypes. Never invoke a getter.
export function weakMapTag(context, previous) {
  const native = nativeSource(context, previous?.native);
  const root = vm.runInContext("this", context);
  const ctor = Object.getOwnPropertyDescriptor(root, "WeakMap")?.value;
  const symbol = Object.getOwnPropertyDescriptor(root, "Symbol")?.value;
  if (previous) {
    assert.equal(ctor, previous.ctor, "changed WeakMap");
    assert.equal(symbol, previous.symbol, "changed Symbol");
  }
  const tag = Object.getOwnPropertyDescriptor(symbol, "toStringTag")?.value;
  assert.equal(tag, Symbol.toStringTag);
  const chain = [ctor, native.functionProto, native.objectProto];
  for (const [index, owner] of chain.entries()) {
    // Formatting a mismatched object in an assertion can read its tag.
    assert.ok(Reflect.getPrototypeOf(owner) === (chain[index + 1] ?? null), "changed prototype chain");
    assert.ok(Reflect.getOwnPropertyDescriptor(owner, tag) === undefined, "unexpected tag descriptor");
  }
  const tagLookup = { receiver: "%WeakMap%", key: "Symbol.toStringTag", prototype: "%Function.prototype%", own: false };
  return { native, ctor, symbol, deployment: { ...native.deployment, tagLookup } };
}

// Read descriptors from the pristine realm, then verify the same identities
// after evaluation. An own override or an accessor cannot stand in for call.
export function toStringCall(context, previous) {
  const tag = weakMapTag(context, previous?.tag);
  const { objectProto, functionProto } = tag.native;
  const method = Reflect.getOwnPropertyDescriptor(objectProto, "toString")?.value;
  const call = Reflect.getOwnPropertyDescriptor(functionProto, "call")?.value;
  assert.ok(typeof method === "function" && typeof call === "function", "expected data methods");
  if (previous) {
    assert.ok(method === previous.method, "changed Object.prototype.toString");
    assert.ok(call === previous.call, "changed Function.prototype.call");
  }
  assert.ok(Reflect.getPrototypeOf(method) === functionProto, "changed method prototype");
  assert.ok(Reflect.getOwnPropertyDescriptor(method, "call") === undefined, "own call property");
  const inheritedCall = {
    receiver: "Object.prototype.toString",
    key: "call",
    prototype: "%Function.prototype%",
    own: false,
    value: "Function.prototype.call",
  };
  return { tag, method, call, deployment: { ...tag.deployment, inheritedCall } };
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
