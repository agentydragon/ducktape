import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { runInNewContext } from "node:vm";

function dataIs(object, key, value, writable, enumerable, configurable) {
  const descriptor = Object.getOwnPropertyDescriptor(object, key);
  return (
    descriptor?.value === value &&
    descriptor.writable === writable &&
    descriptor.enumerable === enumerable &&
    descriptor.configurable === configurable
  );
}
const method = Object.getOwnPropertyDescriptor(Error.prototype, "toString");
class EditorError extends Error {}
class AbortedRequest extends DOMException {}
const window = globalThis;
class WindowError extends window.Error {}
class WindowDOMException extends window.DOMException {}
function heritage(derived, base) {
  return (
    Object.getPrototypeOf(derived) === base &&
    Object.getPrototypeOf(derived.prototype) === base.prototype &&
    base.prototype.constructor === base
  );
}
function invalidHeritage(name) {
  const saved = globalThis[name];
  try {
    globalThis[name] = undefined;
    return class extends globalThis[name] {}.name;
  } catch (error) {
    return error.name;
  } finally {
    globalThis[name] = saved;
  }
}
function aliasWrite() {
  const saved = Error.stackTraceLimit;
  try {
    window.Error.stackTraceLimit = 17;
    return Error.stackTraceLimit === 17;
  } finally {
    Error.stackTraceLimit = saved;
  }
}
function rethrow(value) {
  try {
    throw value;
  } catch (caught) {
    if (caught !== value) throw new Error("catch changed thrown-value identity", { cause: caught });
    throw caught;
  }
}
const originalError = new Error("same payload");
const calledError = Error("same payload");
let escapedError;
try {
  rethrow(originalError);
} catch (caught) {
  escapedError = caught;
}
const samePayloadError = new Error("same payload");
const emptyError = new Error();
const undefinedError = new Error(undefined);
const explicitEmpty = Error("");
const rethrowIdentity = [
  escapedError === originalError,
  escapedError !== samePayloadError,
  originalError !== calledError,
  escapedError.message === "same payload",
  calledError.message === "same payload",
  samePayloadError.message === "same payload",
  emptyError.message === "",
  undefinedError.message === "",
  emptyError !== undefinedError,
  [emptyError, undefinedError, explicitEmpty, escapedError].every((error, i) => {
    const expected = [undefined, undefined, "", "same payload"][i];
    if (Object.hasOwn(error, "message") !== (expected !== undefined)) return false;
    return expected === undefined
      ? Object.getOwnPropertyDescriptor(error, "message") === undefined
      : dataIs(error, "message", expected, true, false, true);
  }),
];
const savedMessage = Error.prototype.message;
try {
  Error.prototype.message = "inherited";
  rethrowIdentity.push(emptyError.message === "inherited", explicitEmpty.message === "");
} finally {
  Error.prototype.message = savedMessage;
}
function Alternate() {}
Alternate.prototype.message = "alternate";
const throwing = new Proxy(Alternate, {
  get() {
    throw "lookup";
  },
});
const alternate = Reflect.construct(Error, [], Alternate);
assert.equal(alternate.message, "alternate");
assert.throws(
  () => Reflect.construct(Error, [], throwing),
  (e) => e === "lookup"
);
assert.equal(Reflect.apply(Error, throwing, []).message, "");
assert.equal(Reflect.construct(Error, [], Error).message, "");
// Message text is engine-specific. Compare its descriptor and prototype,
// and check that rethrow preserves the object while a second failure does not.
function badCall() {
  const missing = undefined;
  let saved;
  try {
    try {
      missing();
    } catch (caught) {
      saved = caught;
      throw caught;
    }
  } catch (escaped) {
    assert.equal(escaped, saved);
    return escaped;
  }
  assert.fail("missing call returned");
}
const first = badCall();
assert.notEqual(first, badCall());
assert.equal(Object.getPrototypeOf(first), TypeError.prototype);
assert.equal(typeof first.message, "string");
assert.ok(dataIs(first, "message", first.message, true, false, true));
const foreign = runInNewContext(`
  try { undefined(); }
  catch (error) { ({ error, proto: TypeError.prototype }); }
`);
assert.equal(Object.getPrototypeOf(foreign.error), foreign.proto);
assert.notEqual(foreign.proto, TypeError.prototype);
for (const fail of [
  () => Symbol.keyFor(1),
  () => WeakSet.prototype.add.call(null, 1),
  () => Map.prototype.get.call(null, 1),
  () => Set.prototype.has.call(null, 1),
  () => Reflect.isExtensible(null),
]) {
  assert.throws(fail, TypeError);
}

for (const [expression, kind] of [
  ["late; let late = 1;", "ReferenceError"],
  ["new Array(4294967296);", "RangeError"],
]) {
  // A shadowing binding must not supply the engine's exception prototype.
  const result = runInNewContext(`
    const proto = ${kind}.prototype;
    function capture() {
      const ${kind} = null;
      let saved, side;
      try {
        try {
          side = true;
          ${expression}
          side = false;
        } catch (caught) {
          saved = caught;
          throw caught;
        }
      } catch (escaped) {
        return { escaped, saved, side };
      }
    }
    ({ ...capture(), again: capture().escaped, proto })
  `);
  assert.equal(result.side, true);
  assert.equal(result.escaped, result.saved);
  assert.notEqual(result.escaped, result.again);
  assert.equal(result.escaped.name, kind);
  assert.equal(Object.getPrototypeOf(result.escaped), result.proto);
  assert.equal(Object.getPrototypeOf(result.again), result.proto);
  assert.notEqual(result.proto, globalThis[kind].prototype);
  assert.ok(dataIs(result.escaped, "message", result.escaped.message, true, false, true));
}

const node = [
  Error !== Error.prototype,
  Object.getPrototypeOf(Error) === Function.prototype,
  Object.getPrototypeOf(Error.prototype) === Object.prototype,
  dataIs(Error, "name", "Error", false, false, true),
  dataIs(Error, "length", 1, false, false, true),
  dataIs(Error, "prototype", Error.prototype, false, false, false),
  dataIs(Error.prototype, "constructor", Error, true, false, true),
  dataIs(Error.prototype, "name", "Error", true, false, true),
  dataIs(Error.prototype, "message", "", true, false, true),
  typeof method.value === "function" && method.writable && !method.enumerable && method.configurable,
  heritage(EditorError, Error),
  heritage(AbortedRequest, DOMException),
  Object.getPrototypeOf(DOMException) === Object.getPrototypeOf(Error),
  Object.getPrototypeOf(DOMException.prototype) === Error.prototype,
  DOMException.ABORT_ERR === 20,
  DOMException.prototype.ABORT_ERR === 20,
  DOMException.prototype[Symbol.toStringTag] === "DOMException",
  window.Error === Error,
  window.DOMException === DOMException,
  heritage(WindowError, window.Error),
  heritage(WindowDOMException, window.DOMException),
  Error.stackTraceLimit === 10,
  typeof Error.captureStackTrace === "function",
  aliasWrite(),
  invalidHeritage("Error"),
  invalidHeritage("DOMException"),
  ...rethrowIdentity,
].map(String);
const model = execFileSync(process.env.ERROR_REALM_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, node);
assert(node.slice(0, -rethrowIdentity.length - 2).every((result) => result === "true"));
assert.deepEqual(node.slice(-rethrowIdentity.length - 2, -rethrowIdentity.length), ["TypeError", "TypeError"]);
assert.deepEqual(node.slice(-rethrowIdentity.length), Array(rethrowIdentity.length).fill("true"));
