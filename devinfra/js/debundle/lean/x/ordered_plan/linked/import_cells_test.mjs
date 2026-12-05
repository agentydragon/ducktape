import assert from "node:assert/strict";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { split, writeCertificate } from "../testing/split.mjs";

const root = process.env.TEST_TMPDIR;
const original = path.join(root, "original.mjs");
const spec = path.join(root, "spec.json");
const out = path.join(root, "out");
const provider = "export const value = 7; export const decoy = 7;\n";
writeFileSync(path.join(root, "provider.mjs"), provider);
writeFileSync(
  original,
  'import { value } from "./provider.mjs"; const result = value; export { result, value as live };'
);
writeFileSync(
  spec,
  JSON.stringify({
    entry: "entry.mjs",
    modules: { "entry.mjs": ["#0", "#2"], "worker.mjs": ["#1"] },
    order: ["worker.mjs"],
    sequential: true,
  })
);
const plan = {
  entry: "entry.mjs",
  modules: [
    { name: "entry.mjs", stmts: [0, 2], imports: [["worker.mjs", ["result"]]], exports: [] },
    { name: "worker.mjs", stmts: [1], imports: [["provider.mjs", ["value"]]], exports: [["result", "result"]] },
  ],
};
const certificate = writeCertificate(plan, path.join(root, "certificate.json"));
const request = { source: original, spec, out, certificate, require: "all-outcomes" };
const fresh = split(request);
assert.equal(fresh.status, "refused", fresh.log);
assert.equal(fresh.reasonCode, "certificate_rejected", fresh.log);

mkdirSync(out);
const entryFile = path.join(out, "entry.mjs");
const entry =
  'import { value } from "./provider.mjs"; import { result } from "./worker.mjs"; export { result, value as live };';
writeFileSync(entryFile, entry);
writeFileSync(path.join(out, "provider.mjs"), provider);
writeFileSync(path.join(out, "worker.mjs"), 'import { value } from "./provider.mjs"; export const result = value;');
const before = await import(pathToFileURL(original));
assert.deepEqual({ ...before }, { result: 7, live: 7 });
assert.deepEqual({ ...(await import(pathToFileURL(entryFile))) }, { ...before });
const check = split({ ...request, checkOutput: true });
assert.equal(check.status, "refused", check.log);
assert.equal(check.reason, fresh.reason);
assert.equal(readFileSync(entryFile, "utf8"), entry);
