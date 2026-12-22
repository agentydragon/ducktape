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
    const blank = new Set("");
    const letters = new Set("A😀😀\\ud800A\\udc00");
    const prototype = Object.getPrototypeOf(empty);
    let badReceiver = false;
    try { Object.create(prototype).has("image"); } catch (error) { badReceiver = error instanceof TypeError; }
    const objects = new Set();
    const key = Object.create(prototype);
    const twin = Object.create(prototype);
    const adder = objects.add;
    const first = objects.add(key);
    const missed = objects.has(twin);
    key.changed = true;
    const second = objects.add(key);
    const unchanged = objects.size === 1;
    let badAdd = false;
    try { Object.create(prototype).add(key); } catch (error) { badAdd = error instanceof TypeError; }
    const replacement = objects.has;
    prototype.add = replacement;
    const current = objects.add;
    const replaced = objects.add(twin);
    const saved = adder.call(objects, twin);
    Object.defineProperty(prototype, "add", {get() {throw new Error("unexpected add lookup");}});
    const nullSet = new Set(null);
    const undefinedSet = new Set(undefined);
    [blank.size === 0, letters.size === 4, letters.has("😀"), letters.has("\\ud800"),
      letters.has("\\udc00"), !letters.has("\\ud83d"), !letters.has("\\ude00"),
      editor !== empty, Object.getPrototypeOf(editor) === prototype, prototype.constructor === Set,
      editor.size === 3, editor.has("iframe"), editor.has("image"), !editor.has("changed"), mixed.size === 6,
      mixed.has(NaN), mixed.has(-0), mixed.has(0), mixed.has(false), mixed.has("0"), mixed.has(null),
      mixed.has(undefined), badReceiver, empty.size === 0, nullSet.size === 0, undefinedSet.size === 0,
      first === objects, !missed, second === objects, unchanged, badAdd,
      current === replacement, replaced === false, saved === objects,
      objects.has(key), objects.has(twin), objects.size === 2];
  `)
).map(String);
const model = execFileSync(process.env.PRIMITIVE_SET_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model.slice(0, node.length), node);
assert(node.every((result) => result === "true"));

const traversal = Array.from(
  vm.runInNewContext(`
    const values = new Set(["first"]);
    const receiver = {};
    const inserted = {};
    const observed = [];
    observed.push(values.add(-0).add(NaN).add("second").add(0).add(NaN) === values);
    values.add(inserted).add(inserted);
    observed.push(values.forEach(function(item, duplicate, owner) {
      if (this !== receiver || owner !== values || !Object.is(item, duplicate)) throw Error("callback call");
      if (item === "first") owner.add("during first").add();
      if (item === "second") owner.add("during second").add("during first");
      observed.push(item === inserted ? "inserted" : Object.is(item, -0) ? "-0" : item);
    }, receiver));
    observed.push(values.size);
    try { values.forEach(item => { observed.push(item); throw "callback"; }); }
    catch (reason) { observed.push(reason); }
    observed.push(new Set().forEach(() => {}));
    for (const attempt of [() => new Set().forEach(), () => new Set().forEach({}),
        () => ({ forEach: values.forEach }).forEach(() => {})]) {
      try { attempt(); throw Error("accepted incompatible Set.forEach call"); }
      catch (error) { if (!(error instanceof TypeError)) throw error; observed.push(error.name); }
    }
    observed;
  `)
).map(String);
assert.deepEqual(model.slice(node.length), traversal);
