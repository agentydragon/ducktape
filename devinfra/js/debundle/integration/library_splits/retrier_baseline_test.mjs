import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, readFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { authoredArgs, memberModule, writeAuthoredSpec } from "./authored_spec.mjs";

const packageRoot = process.argv[2];
const { name, version, type, exports } = JSON.parse(readFileSync(path.join(packageRoot, "package.json"), "utf8"));
assert.deepEqual(
  [name, version, type, exports.import.default],
  ["@humanwhocodes/retry", "0.4.3", "module", "./dist/retrier.js"]
);
const source = path.join(packageRoot, exports.import.default);
const originalBytes = readFileSync(source);
assert.equal(
  createHash("sha256").update(originalBytes).digest("hex"),
  "86a1ccc63d7cce261886d404d4e3aa38dd40bbf802d9c3e9340ca047e5e86e66"
);

async function observe(entry) {
  const { Retrier } = await import(pathToFileURL(entry));
  const retrier = new Retrier(() => false);
  await assert.rejects(
    retrier.retry(async () => {
      throw new Error("failed");
    }),
    /failed/
  );
  return retrier.retry(async () => 42);
}

const tmp = process.env.TEST_TMPDIR;
const entry = path.join(tmp, "entry.mjs");
copyFileSync(source, entry);
const spec = writeAuthoredSpec(tmp, entry, {
  owner: "retry-limits",
  module: memberModule("MAX_TASK_TIMEOUT", "MAX_TASK_DELAY", "MAX_CONCURRENCY"),
});
const split = path.join(tmp, "operations");
const verdict = JSON.parse(
  execFileSync(process.env.DEBUNDLE, authoredArgs(spec, spec.entry, split), { encoding: "utf8" })
);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, "certified_startup");
assert.equal(verdict.guarantee, "all_outcomes");
assert.ok(verdict.modules.length > 1);
const original = await observe(source);
assert.equal(original, 42);
assert.equal(await observe(path.join(split, "entry.mjs")), original);
