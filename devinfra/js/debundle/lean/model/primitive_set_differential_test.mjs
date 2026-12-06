import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const node = Array.from(
  vm.runInNewContext(`
    const input = ["iframe", "embeddable", "image"];
    const editor = new Set(input);
    input[0] = "changed";
    const mixed = new Set([NaN, NaN, -0, 0, false, "0", undefined, null]);
    const empty = new Set();
    const prototype = Object.getPrototypeOf(empty);
    let badReceiver = false;
    try { Object.create(prototype).has("image"); } catch (error) { badReceiver = error instanceof TypeError; }
    Object.defineProperty(prototype, "add", {get() {throw new Error("unexpected add lookup");}});
    const nullSet = new Set(null);
    const undefinedSet = new Set(undefined);
    [editor !== empty, Object.getPrototypeOf(editor) === prototype, prototype.constructor === Set,
      editor.size === 3, editor.has("iframe"), editor.has("image"), !editor.has("changed"), mixed.size === 6,
      mixed.has(NaN), mixed.has(-0), mixed.has(0), mixed.has(false), mixed.has("0"), mixed.has(null),
      mixed.has(undefined), badReceiver, empty.size === 0, nullSet.size === 0, undefinedSet.size === 0];
  `)
).map(String);
const model = execFileSync(process.env.PRIMITIVE_SET_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, node);
assert(node.every((result) => result === "true"));
