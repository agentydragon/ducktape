import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const node = Array.from(
  vm.runInNewContext(`
    let getterCalls = 0;
    const prototype = { ResizeObserver: function ResizeObserver() {} };
    const window = Object.create(prototype);
    Object.defineProperty(window, "top", { get() { getterCalls++; throw Error("read"); } });
    const inherited = Object.create({ inherited: 1 });
    const windowAlias = window;
    const accessor = Object.defineProperty({}, "getter", {
      get() { getterCalls++; throw Error("read"); },
    });
    let badReceiver;
    try { "top" in 3; badReceiver = "unexpected"; }
    catch (error) { badReceiver = error instanceof TypeError ? "TypeError" : "unexpected"; }
    ["top" in window, "showOpenFilePicker" in window, "ResizeObserver" in window,
      "inherited" in inherited, "getter" in accessor, getterCalls === 0,
      "top" in windowAlias, badReceiver];
  `)
).map(String);
const model = execFileSync(process.env.HOST_IN_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model.slice(0, 5), node.slice(0, 5));
assert.equal(node[5], "true", "the `in` operator must not call a getter");
assert.deepEqual(model.slice(5, 6), [node[6]], "the host classifier covers dynamically named identities");
assert.deepEqual(model.slice(6), ["unknown", "unknown", node[7]]);
