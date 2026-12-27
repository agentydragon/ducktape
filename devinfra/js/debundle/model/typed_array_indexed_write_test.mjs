import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const native = Array.from(
  vm.runInNewContext(`
    const view = new Uint8Array(1);
    Reflect.set(view, "0", 258.9);
    const valid = "set-valid:" + view[0];

    const oobSet = Reflect.set(view, "1", 9);
    const oob = "set-oob-number:" + oobSet + ":" + view[0];
    let objectConversions = 0;
    const oobValue = { valueOf() { objectConversions++; return 7; } };
    const oobObjectSet = Reflect.set(view, "1", oobValue);
    const oobObject = "set-oob-object:" + oobObjectSet + ":" + objectConversions + ":" + view[0];

    let oobSymbolThrew = false;
    try { Reflect.set(view, "1", Symbol()); }
    catch (error) { oobSymbolThrew = error instanceof TypeError; }
    const oobSymbol = "set-oob-symbol:" + (oobSymbolThrew ? "type-error" : "success") + ":" + view[0];

    let symbolThrew = false;
    try { Reflect.set(view, "0", Symbol()); }
    catch (error) { symbolThrew = error instanceof TypeError; }
    const symbol = "set-inbounds-symbol:" + (symbolThrew ? "type-error" : "success") + ":" + view[0];

    const inBoundsDefine = Reflect.defineProperty(view, "0", { value: 7 });
    const define = "define-inbounds:" + inBoundsDefine + ":" + view[0];
    const outOfBoundsDefine = Reflect.defineProperty(view, "1", { value: 9 });
    const defineOob = "define-oob:" + outOfBoundsDefine + ":" + view[0];

    let negativeZero;
    try { view["-0"] = Symbol.iterator; }
    catch (error) { if (error instanceof TypeError) negativeZero = "type-error"; }
    view["01"] = Symbol.iterator;
    const ordinary = view["01"] === Symbol.iterator ? "stored" : "missing";
    const keys = "symbol-keys:" + negativeZero + ":" + ordinary;

    [valid, oob, oobObject, oobSymbol, symbol, define, defineOob, keys];
  `)
).map(String);
const model = execFileSync(process.env.TYPED_ARRAY_INDEXED_WRITE_TEST, {
  encoding: "utf8",
})
  .trimEnd()
  .split("\n");

// Set agrees for primitive conversion, bounds, and Symbol errors. The model
// cannot convert an object value, even when its index is out of bounds. It
// also deliberately reports typed-array Define as unsupported; native results
// pin the missing in-bounds true / OOB false behavior without claiming parity.
assert.deepEqual(model, [
  "set-valid:2",
  "set-oob-number:completed:2",
  "set-oob-object:blocked",
  "set-oob-symbol:type-error:2",
  "set-inbounds-symbol:type-error:2",
  "define-inbounds:unsupported",
  "define-oob:unsupported",
  "symbol-keys:type-error:stored",
]);
assert.deepEqual(native.slice(0, 2), ["set-valid:2", "set-oob-number:true:2"]);
assert.deepEqual(native.slice(2, 3), ["set-oob-object:true:1:2"]);
assert.deepEqual(native.slice(3, 5), ["set-oob-symbol:type-error:2", "set-inbounds-symbol:type-error:2"]);
assert.deepEqual(native.slice(5, 7), ["define-inbounds:true:7", "define-oob:false:7"]);
assert.equal(native[7], model[7]);
