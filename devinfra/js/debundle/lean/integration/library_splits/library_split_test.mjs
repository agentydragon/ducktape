import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import path from "node:path";
import { smoke } from "./smoke.mjs";

const input = path.resolve(process.argv[2]);
const library = path.basename(input, ".mjs");
const spec = path.join(import.meta.dirname, library);
const out = path.join(process.env.TEST_TMPDIR, "split");
const baseline = await smoke(library, input);
assert.ok(baseline.ok, baseline.error);

const run = spawnSync(
  process.env.OPERATIONS,
  [
    "--placement-only",
    "--spec-config",
    path.join(spec, "config.yaml"),
    "--modules-root",
    path.join(spec, "modules"),
    "--chunk",
    `main=${library}.mjs`,
    input,
    out,
  ],
  { encoding: "utf8" }
);
assert.ifError(run.error);
assert.equal(run.status, 0, run.stdout + run.stderr);

const entry = path.join(out, path.basename(input));
const api = await import(entry);
assert.deepEqual(Object.keys(api), Object.keys(await import(input)));
const { moves } = JSON.parse(run.stdout);
assert.ok(moves.length > 0);
for (const { target } of moves) {
  const moved = await import(path.join(out, target));
  for (const name of Object.keys(moved)) {
    if (Object.hasOwn(api, name)) assert.equal(api[name], moved[name], name);
  }
}
assert.deepEqual(await smoke(library, entry), baseline);
