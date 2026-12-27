import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const node = Array.from(
  vm.runInNewContext(`
    const rangeError = (f) => {try { f(); return false; } catch (e) {return e instanceof RangeError;}};
    function singleArgument(make) {
      function lengthIs(array, n) {
        const d = Object.getOwnPropertyDescriptor(array, "length");
        return Object.is(d.value, n) && d.writable && !d.enumerable && !d.configurable;
      }
      const zero = make(-0), max = make(4294967295), number = make(2), text = make("2");
      const item = Object.getOwnPropertyDescriptor(text, "0");
      return [lengthIs(zero, 0), Reflect.ownKeys(zero).length === 1,
        lengthIs(max, 4294967295), Reflect.ownKeys(max).length === 1,
        lengthIs(number, 2), Reflect.ownKeys(number).length === 1,
        lengthIs(text, 1), item.value === "2" && item.writable && item.enumerable && item.configurable,
        rangeError(() => make(-1)), rangeError(() => make(2.5)), rangeError(() => make(4294967296))];
    }
    const called = singleArgument(x => Array(x));
    const constructed = singleArgument(x => new Array(x));
    const sparse = new Array(3);
    const first = [sparse.length === 3, !Object.hasOwn(sparse, "0"), !Object.hasOwn(sparse, "1")];
    sparse[1] = undefined;
    const filled = [
      Object.getOwnPropertyDescriptor(sparse, "1")?.value === undefined &&
        Object.getOwnPropertyDescriptor(sparse, "1")?.writable === true &&
        Object.getOwnPropertyDescriptor(sparse, "1")?.enumerable === true &&
        Object.getOwnPropertyDescriptor(sparse, "1")?.configurable === true,
      !Object.hasOwn(sparse, "0"), sparse.length === 3,
    ];
    Object.defineProperty(sparse, "length", {writable: false});
    sparse[2] = "last";
    const frozenLength = [sparse[2] === "last", sparse.length === 3 &&
      Object.getOwnPropertyDescriptor(sparse, "length").writable === false];
    const one = Array(undefined);
    const denseOne = [Object.hasOwn(one, "0") && one[0] === undefined, one.length === 1];
    const two = new Array(1, 2);
    const denseTwo = [two[0] === 1, two[1] === 2, two.length === 2];
    Object.defineProperty(Array.prototype, "0", {set(v) {}, configurable: true});
    const inherited = new Array(3);
    inherited[0] = 7;
    const setter = [!Object.hasOwn(inherited, "0"), inherited.length === 3];
    delete Array.prototype[0];
    Array.prototype.length = 0;
    const xs = [5, 6];
    const proto = Array.prototype;
    const originalMethod = typeof proto.at === "function" && proto.at === xs.at;
    const replacement = function(index) { return this[index] + 100; };
    proto.at = replacement;
    const methodDescriptor = Object.getOwnPropertyDescriptor(proto, "at");
    proto[4294967295] = 1;
    const prototype = [proto === Object.getPrototypeOf(xs), Array.isArray(proto), originalMethod,
      Array.prototype.at === replacement, xs.at === replacement, xs.at(0) === 105,
      methodDescriptor.writable && !methodDescriptor.enumerable && methodDescriptor.configurable,
      proto[4294967295] === 1, proto.length === 0, xs.length === 2];
    delete proto.at;
    const revoked = Proxy.revocable([], {});
    revoked.revoke();
    const typeError = (f) => {try { f(); return false; } catch (e) {return e instanceof TypeError;}};
    const brands = [Array.isArray([1]) === true, Array.isArray([1], {}) === true,
      Array.isArray({length: 1}) === false, Array.isArray(Object.create([1])) === false,
      Array.isArray(null) === false, Array.isArray() === false,
      Array.isArray(new Proxy([], {})) === true, Array.isArray(new Proxy({}, {})) === false,
      typeError(() => Array.isArray(revoked.proxy))];
    const window = globalThis;
    const objectProto = Object.prototype;
    const alias = window.Object.prototype;
    const instance = {};
    alias.extraProperty = 42;
    const objectPrototype = [objectProto === Object.getPrototypeOf(instance), alias === objectProto,
      objectProto.extraProperty === 42, instance.extraProperty === 42];
    const native = Array;
    globalThis.Array = 0;
    const array = [];
    const saved = array.constructor;
    const inheritedLength = [].constructor(2).length;
    native.prototype.constructor = 7;
    const constructors = [saved === native, Array === 0, inheritedLength === 2, array.constructor === 7, saved(3).length === 3];
    function PrimitiveBase() { return 7; }
    const primitiveBase = new PrimitiveBase();
    const constructorReplacement = {};
    function ObjectBase() { return constructorReplacement; }
    function HostBase() { return native; }
    const baseConstructors = [
      Object.getPrototypeOf(primitiveBase) === PrimitiveBase.prototype,
      new ObjectBase() === constructorReplacement,
      new HostBase() === native,
    ];
    function OpaquePrimitive() { return 7; }
    function OpaqueHost() { return native; }
    const returnedError = new TypeError("returned error");
    function OpaqueError() { return returnedError; }
    const opaqueConstructors = [
      Object.getPrototypeOf(new OpaquePrimitive()) === OpaquePrimitive.prototype,
      new OpaqueHost() === native,
      new OpaqueError() === returnedError,
    ];
    function ClosureProto() {}
    ClosureProto.prototype = native;
    function OpaqueProto() {}
    OpaqueProto.prototype = native;
    const opaquePrototypes = [
      Object.getPrototypeOf(new ClosureProto()) === native,
      Object.getPrototypeOf(new OpaqueProto()) === native,
    ];
    [...called, ...constructed, ...first, ...filled, ...frozenLength, ...denseOne, ...denseTwo, ...setter,
      ...prototype, xs.at === undefined, ...brands, ...objectPrototype, ...constructors,
      ...baseConstructors, ...opaqueConstructors, ...opaquePrototypes];
  `)
).map(String);
const model = execFileSync(process.env.ARRAY_CONSTRUCTOR_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, node);
assert(node.every((result) => result === "true"));
