import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const node = Array.from(
  vm.runInNewContext(`
    const last = ["z", "last"];
    const pairs = [["z", "KeyZ"], ["y", "KeyY"], last, [NaN, null], [-0, "zero"]];
    const shortcut = new Map(pairs);
    last[1] = "changed";
    const empty = new Map();
    const prototype = Object.getPrototypeOf(empty);
    let badReceiver = false;
    try { Object.create(prototype).get("z"); } catch (error) { badReceiver = error instanceof TypeError; }
    [shortcut !== empty, Object.getPrototypeOf(shortcut) === prototype, prototype.constructor === Map,
      shortcut.get("z") === "last", shortcut.get("y") === "KeyY", shortcut.get("x") === undefined,
      shortcut.get(NaN) === null, shortcut.get(0) === "zero", empty.get("z") === undefined, badReceiver];
  `)
).map(String);
const model = execFileSync(process.env.PRIMITIVE_MAP_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, node);
assert(node.every((result) => result === "true"));
