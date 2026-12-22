import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const modifier = /\bCtrlOrCmd\b/gi;
const characterClass = new RegExp(String.raw`[a|_\[\]]`, "g");
const replacedClass = "🙂a|b_[Q]".replace(characterClass, "-");
assert.equal(replacedClass, "🙂--b--Q-");
const node = [
  replacedClass,
  String(characterClass.lastIndex),
  "ctrlorcmd+CtrlOrCmd+CtrlOrCmd_+xCtrlOrCmd".replace(modifier, "Ctrl"),
  String(modifier.lastIndex),
  "return ENTER".replace(/\b(Enter|Return)\b/i, "Enter"),
  "cat catapult cat".replace(new RegExp(String.raw`\bcat\b`, "g"), "x"),
  "cat,dog!CAT".replace(/\b(cat|dog)\b/gi, ""),
  "cat.cat".replace(/\bcat\b/, "🐾"),
];
const model = execFileSync(process.env.REGEXP_WORD_REPLACE_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model.slice(0, node.length), node);
assert.deepEqual(model.slice(node.length, node.length + 4), Array(4).fill("unknown"));
assert.deepEqual(model.slice(node.length + 4), Array(3).fill("world-fallback"));

assert.equal("cat".replace(/\bca.\b/g, "x"), "x");
assert.equal("Enter Enter".replace(/\b(Enter)\b/g, "$1"), "Enter Enter");
assert.equal("cát cat".replace(/\bcat\b/g, "x"), "cát x");
const dirtyLastIndex = /\bcat\b/g;
dirtyLastIndex.lastIndex = 1;
assert.equal("cat cat".replace(dirtyLastIndex, "x"), "x x");

const symbolReplace = /\bcat\b/g;
symbolReplace[Symbol.replace] = () => "hook";
assert.equal("cat".replace(symbolReplace, "x"), "hook");

const exec = RegExp.prototype.exec;
const execShadowed = /\bcat\b/g;
Object.getPrototypeOf(execShadowed).exec = () => null;
assert.equal("cat".replace(execShadowed, "x"), "cat");
RegExp.prototype.exec = exec;

const accessorPrototype = Object.create(null, {
  [Symbol.replace]: {
    configurable: true,
    get() {
      return () => "accessor";
    },
  },
});
assert.equal("cat".replace(Object.create(accessorPrototype), "x"), "accessor");
