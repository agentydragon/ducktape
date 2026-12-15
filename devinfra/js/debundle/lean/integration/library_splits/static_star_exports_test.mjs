import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "star-exports-"));
function stage(name, sources) {
  const dir = path.join(tmp, name);
  mkdirSync(dir);
  for (const [file, source] of Object.entries(sources)) writeFileSync(path.join(dir, file), source);
  return {
    load: (file) => import(pathToFileURL(path.join(dir, file)).href),
  };
}
const entry = "app.mjs";
const sources = {
  "provider.mjs": "export let value = false; export const only = true; export default true;",
  "other.mjs": "export let value = false;",
  "left.mjs": 'export * from "./provider.mjs";',
  "right.mjs": 'import { value, only } from "./provider.mjs"; export { value, only };',
  "diamond.mjs": 'export * from "./left.mjs"; export * from "./right.mjs";',
  "conflict.mjs": 'export * from "./diamond.mjs"; export * from "./other.mjs";',
  "barrel.mjs": 'export * from "./conflict.mjs"; export { value as value } from "./diamond.mjs";',
  [entry]:
    'import {value, only} from "./barrel.mjs"; import {value as direct} from "./provider.mjs"; ' +
    'import {value as distinct} from "./other.mjs"; export {value, only, direct, distinct};',
};
// The producer itself executes the same write after linking both import paths.
sources["provider.mjs"] += " value = true;";
const original = stage("original", sources);
const reread = stage("reread", {
  ...sources,
  "diamond.mjs": '// A fresh parse with different offsets.\nexport * from "./left.mjs";\nexport * from "./right.mjs";',
});
const wrong = stage("wrong-provider", {
  ...sources,
  "barrel.mjs": sources["barrel.mjs"].replace('from "./diamond.mjs"', 'from "./other.mjs"'),
});
const badImport = stage("ambiguous-import", {
  ...sources,
  [entry]: 'import { value } from "./conflict.mjs"; export { value };',
});
const badDefault = stage("default-import", {
  ...sources,
  [entry]: 'import value from "./diamond.mjs"; export { value };',
});
for (const tree of [original, reread]) {
  const app = await tree.load(entry);
  assert.deepEqual([app.value, app.direct, app.only, app.distinct], [true, true, true, false]);
  assert.deepEqual(Object.keys(await tree.load("diamond.mjs")), ["only", "value"]);
  assert.deepEqual(Object.keys(await tree.load("conflict.mjs")), ["only"]);
}
assert.equal((await wrong.load(entry)).value, false);
await assert.rejects(badImport.load(entry), { name: "SyntaxError" });
await assert.rejects(badDefault.load(entry), { name: "SyntaxError" });
