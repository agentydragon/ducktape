import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const native = Array.from(
  vm.runInNewContext(`
    const sparse = ["removed"];
    delete sparse[0];
    Array.prototype[0] = "inherited";
    const inherited = sparse.includes("inherited");
    const inheritedUndefined = sparse.includes(undefined);
    delete Array.prototype[0];
    const missing = sparse.includes(undefined);
    const same = {};
    const other = {};
    const objectArray = [same];
    const early = ["match"];
    Object.defineProperty(early, "1", {get() {throw new Error("read too far");}});
    const generic = {length: "2.9", 1: "last"};
    const includes = Array.prototype.includes;
    [
      [NaN].includes(NaN), inherited, inheritedUndefined, missing,
      objectArray.includes(same), objectArray.includes(other), early.includes("match"),
      includes.call(generic, "last", -1, 42), includes.call(generic), includes.call(generic, "last", 2),
      includes.call({}, undefined, {valueOf() {throw new Error("converted offset");}}),
      includes.call("abc", "b", 1),
    ];
  `)
).map(String);

const model = execFileSync(process.env.ARRAY_INCLUDES_TEST, { encoding: "utf8" }).trimEnd().split("\n");

assert.deepEqual(model, native);
assert(native.every((result) => result === "true" || result === "false"));
