import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { frontBundle, frontTree } from "./frontend.mjs";
import { checkMutations } from "./mutate.mjs";
import { pairFiles } from "./pair.mjs";

function fixture(source) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR ?? tmpdir(), "mutation_"));
  const tree = path.join(dir, "out");
  mkdirSync(tree);
  const entry = path.join(tree, "entry.js");
  writeFileSync(entry, source);
  const files = ["bundle.json", "output.json", "cert.json"].map((name) => path.join(dir, name));
  writeFileSync(files[0], JSON.stringify(frontBundle(entry)));
  writeFileSync(files[1], JSON.stringify(frontTree(tree, "entry.js")));
  pairFiles(...files);
  return files;
}

const tiny = fixture("export const x = true;");
const single = checkMutations(...tiny, { seed: 17 });
assert.equal(single.total, 1);
assert.equal(single.rejected.literal, 1);

const program = "const z = 3; function sub(a, b) { const c = a + b; return c - z; } console.log(sub(z, 1));";
const many = fixture(program);
const report = checkMutations(...many, { seed: 17, count: 6 });
assert.deepEqual(report.rejected, {
  literal: 1,
  operator: 1,
  topReference: 1,
  localReference: 1,
  dropStatement: 1,
  swapArguments: 1,
});
assert.throws(() => checkMutations(...many, { find: () => ({}) }), /no distinct mutants/);
assert.throws(() => checkMutations(...many, { count: 1 }), /misses applicable kind/);
// Repeated drops produce one distinct tree. Equal call arguments must not produce a swap.
const repeated = fixture("function f(a) { console.log(a, a); console.log(a, a); }");
const drops = checkMutations(...repeated);
assert.equal(drops.total, 1);
assert.equal(drops.rejected.dropStatement, 1);

// Literal edits alone must not mask an applicable swap past an equal pair.
const later = fixture("console.log(1, 1, 2);");
assert.equal(checkMutations(...later, { count: 2 }).rejected.swapArguments, 1);
assert.throws(() => checkMutations(...later, { count: 1 }), /misses applicable kind swapArguments/);

// Even a single statement can be dropped. Here it is the only possible edit.
const singleton = fixture("function stop() { return; }");
assert.equal(checkMutations(...singleton).rejected.dropStatement, 1);

// A real alpha-renaming changes the output but still passes with the original certificate.
const renamed = fixture(program.replace("a, b", "x, b").replace("a + b", "x + b"));
const { modules } = JSON.parse(readFileSync(renamed[1], "utf8"));
const find = (node) => ({ rename: [{ node, key: "modules", value: modules }].values() });
assert.throws(() => checkMutations(...many, { find }), /SURVIVED rename: accept/);
console.log({ single, report, drops });
