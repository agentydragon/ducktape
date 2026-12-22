import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdtempSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "selected-"));
const fixture = path.join(import.meta.dirname, "../../fixtures/cli");
execFileSync(
  process.env.COMMON_STAGE,
  [path.join(fixture, "arithmetic_order"), path.join(fixture, "captures_startup"), root],
  { stdio: "inherit" }
);

for (const [file, config, expected] of [
  ["snapshot.mjs", "snapshot", { area: 42, balance: 10, before: 10 }],
  ...["cross", "independent"].map((config) => [
    "entry.mjs",
    config,
    { area: 42, balance: 15, before: 10, after: 15, base: 3, fee: 5, posted: 15 },
  ]),
  ["constant.mjs", "safe", { calls: 0, snapshot: 0, marker: 1, answer: 42 }],
  ["capture.mjs", "safe", { calls: 3, snapshot: 3, marker: 1, answer: 3 }],
  ["write.mjs", "safe", { calls: 1, snapshot: 0, marker: 1, answer: 42 }],
]) {
  const api = await import(pathToFileURL(path.join(root, file + "-" + config + ".yaml", file)));
  assert.deepEqual({ ...api }, expected);
}

for (const file of ["constant.mjs", "capture.mjs"]) {
  assert.equal(existsSync(path.join(root, file + "-unsafe.yaml")), false);
}
