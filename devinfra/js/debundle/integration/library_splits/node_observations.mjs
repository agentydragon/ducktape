import assert from "node:assert/strict";
import { isArgumentsObject, isProxy } from "node:util/types";
import { runInContext } from "node:vm";
import { nativeSource, toStringCall, weakMapTag } from "./entry_graph.mjs";

// Run only in a fresh realm or with the original identities from that realm.
// Matching source text in a second realm cannot identify the Function constructor.
export function observeNodeVm(context, previous) {
  const native = nativeSource(context, previous?.native);
  const global = runInContext("this", context);
  assert.ok(Reflect.getOwnPropertyDescriptor(global, "globalThis")?.value === global);
  const getGlobal = Reflect.apply(native.fn, undefined, ["return this"]);
  assert.ok(Reflect.apply(getGlobal, undefined, []) === global, "compiled function belongs to another realm");
  const deployment = { ...native.deployment, profile: "node_isolated_vm", codeGeneration: { strings: true } };
  return { native, deployment };
}

// Supply the descriptor in the fresh realm before loading the entry. Inspect
// only presence, never [[Get]], and recheck the receiver and links on exit.
export function observeDefineProperty(ownDescriptor) {
  return (context, previous) => {
    const native = nativeSource(context, previous?.native);
    const fn = Reflect.getOwnPropertyDescriptor(native.object, "defineProperty")?.value;
    assert.ok(typeof fn === "function" && (!previous || fn === previous.fn), "changed defineProperty");
    const key = Symbol.toStringTag;
    if (!previous && ownDescriptor) Object.defineProperty(fn, key, ownDescriptor);
    const own = Reflect.getOwnPropertyDescriptor(fn, key) !== undefined;
    assert.equal(own, Boolean(ownDescriptor), "changed own tag presence");
    assert.ok(
      Reflect.getPrototypeOf(fn) === native.functionProto &&
        Reflect.getPrototypeOf(native.functionProto) === native.objectProto &&
        Reflect.getPrototypeOf(native.objectProto) === null,
      "changed callable prototype chain"
    );
    const definePropertyTag = {
      receiver: "%Object.defineProperty%",
      key: "Symbol.toStringTag",
      prototype: "%Function.prototype%",
      own,
    };
    return { native, fn, deployment: { ...native.deployment, definePropertyTag } };
  };
}

// Validate the data methods and the tag-free chain before calling either
// intrinsic. Repeat in the same realm after the module has run.
export function observeBuiltin(context, previous) {
  const methods = toStringCall(context, previous?.methods);
  const { ctor } = methods.tag;
  assert.equal(Reflect.get(ctor, Symbol.toStringTag), undefined);
  const weakMapToString = {
    callee: "%Object.prototype.toString%",
    receiver: "%WeakMap%",
    arguments: [],
    result: Reflect.apply(methods.method, ctor, []),
  };
  return { methods, deployment: { ...methods.deployment, weakMapToString } };
}

// Object.prototype.toString checks IsArray and the arguments exotic case
// before IsCallable. Observe those facts without consulting the result.
export function observeMethodCall(ownDescriptor) {
  const observeMethod = observeDefineProperty(ownDescriptor);
  return (context, previous) => {
    const method = observeMethod(context, previous?.method);
    const methods = toStringCall(context, previous?.methods);
    const { fn } = method;
    const ordinaryCallable = typeof fn === "function" && !isProxy(fn) && !Array.isArray(fn) && !isArgumentsObject(fn);
    assert.equal(ordinaryCallable, true);
    const deployment = {
      ...method.deployment,
      inheritedCall: methods.deployment.inheritedCall,
      definePropertyTag: { ...method.deployment.definePropertyTag, ordinaryCallable },
    };
    return { method, methods, deployment };
  };
}

// The caller has already checked the original receiver's own data
// descriptor. Apply the source method from that same fresh realm.
export function measuredSource(native, receiver, fn) {
  assert.ok(Reflect.getPrototypeOf(fn) === native.functionProto, "foreign source receiver");
  return { callee: native.deployment.callee, receiver, arguments: [], source: Reflect.apply(native.method, fn, []) };
}

// Revalidate the constructor and source method before each observation.
// Only pass the two native source records to Operations.
export function observeSources(context, previous) {
  const tag = weakMapTag(context, previous?.tag);
  const { native, ctor } = tag;
  const weakMapSource = measuredSource(native, "%WeakMap%", ctor);
  return { tag, deployment: { ...native.deployment, weakMapSource } };
}

// All observers run in the entry's own VM. Do not reuse the earlier records
// from independent constructor, method or compilation fixtures.
export function observeVmIntrinsics(context, previous) {
  const vm = observeNodeVm(context, previous?.vm);
  const builtin = observeBuiltin(context, previous?.builtin);
  const method = observeMethodCall()(context, previous?.method);
  const sources = observeSources(context, previous?.sources);
  assert.ok(vm.native.fn === sources.tag.native.fn && builtin.methods.tag.ctor === sources.tag.ctor);
  const deployment = {
    ...vm.deployment,
    tagLookup: builtin.deployment.tagLookup,
    inheritedCall: builtin.deployment.inheritedCall,
    weakMapToString: builtin.deployment.weakMapToString,
    weakMapSource: sources.deployment.weakMapSource,
    definePropertyTag: method.deployment.definePropertyTag,
    definePropertySource: measuredSource(vm.native, method.deployment.definePropertyTag.receiver, method.method.fn),
  };
  return { vm, builtin, method, sources, deployment };
}

export function observeCreate(context, previous) {
  const vm = observeNodeVm(context, previous?.vm);
  const methods = toStringCall(context, previous?.methods);
  const { native } = vm;
  const fn = Reflect.getOwnPropertyDescriptor(native.object, "create")?.value;
  assert.ok(typeof fn === "function" && (!previous || fn === previous.fn), "changed Object.create");
  assert.ok(!isProxy(fn) && !Array.isArray(fn) && !isArgumentsObject(fn));
  assert.ok(Reflect.getOwnPropertyDescriptor(fn, Symbol.toStringTag) === undefined, "unexpected create tag");
  const createTag = {
    receiver: "%Object.create%",
    key: "Symbol.toStringTag",
    prototype: "%Function.prototype%",
    own: false,
    ordinaryCallable: true,
  };
  const deployment = {
    ...vm.deployment,
    inheritedCall: methods.deployment.inheritedCall,
    createTag,
    createSource: measuredSource(native, createTag.receiver, fn),
  };
  return { vm, methods, fn, deployment };
}

export function observeConstructors(names) {
  return (context, previous) => {
    const vm = observeNodeVm(context, previous?.vm);
    const methods = toStringCall(context, previous?.methods);
    const root = runInContext("this", context);
    const constructors = {};
    const deployment = { ...vm.deployment, inheritedCall: methods.deployment.inheritedCall };
    for (const name of names) {
      const fn = Reflect.getOwnPropertyDescriptor(root, name)?.value;
      assert.ok(typeof fn === "function" && (!previous || fn === previous.constructors[name]), "changed constructor");
      assert.ok(!isProxy(fn) && !Array.isArray(fn) && !isArgumentsObject(fn));
      assert.ok(Reflect.getOwnPropertyDescriptor(fn, Symbol.toStringTag) === undefined);
      constructors[name] = fn;
      const field = name[0].toLowerCase() + name.slice(1);
      const receiver = `%${name}%`;
      deployment[field + "Tag"] = {
        receiver,
        key: "Symbol.toStringTag",
        prototype: "%Function.prototype%",
        own: false,
        ordinaryCallable: true,
      };
      deployment[field + "Source"] = measuredSource(vm.native, receiver, fn);
    }
    return { vm, methods, constructors, deployment };
  };
}
