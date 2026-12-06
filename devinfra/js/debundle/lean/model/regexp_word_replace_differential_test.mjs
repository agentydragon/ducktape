import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const pattern = String.raw`\b(cat|dog)\b`;
const globalIgnoreCase = new RegExp(pattern, "gi");
const node = [
  "Cat dog cat_ scatter DOG!".replace(globalIgnoreCase, "x"),
  String(globalIgnoreCase.lastIndex),
  "cat CAT dog".replace(new RegExp(String.raw`\b(cat)\b`, "i"), "fox"),
  "cat CAT cat".replace(new RegExp(String.raw`\bcat\b`, "g"), "x"),
];
const model = execFileSync(process.env.REGEXP_WORD_REPLACE_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model.slice(0, node.length), node);
assert.deepEqual(model.slice(node.length), ["unknown", "unknown", "unknown", "unknown"]);

assert.equal("cat".replace(new RegExp(String.raw`\bca.\b`, "g"), "x"), "x");
assert.equal("cat cat".replace(new RegExp(String.raw`\bcat\b`, "g"), "$&"), "cat cat");
assert.equal("cát cat".replace(new RegExp(String.raw`\bcat\b`, "g"), "x"), "cát x");
const dirtyLastIndex = new RegExp(String.raw`\bcat\b`, "g");
dirtyLastIndex.lastIndex = 1;
assert.equal("cat cat".replace(dirtyLastIndex, "x"), "x x");
