import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

const fixture = path.join(import.meta.dirname, "fixtures/retained_requests");

const run = (tree) => execFileSync(process.execPath, [path.join(tree, "entry.mjs")], { encoding: "utf8" });

// The third move takes the entry's last read of `first` into a worker. The entry
// still requests `first.mjs` before `second.mjs`, so the two effects keep their order.
test("an importer keeps an earlier request whose last named use moved into a later worker", () => {
  const out = path.join(process.env.TEST_TMPDIR, "split");
  const split = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.equal(split.status, 0, split.stdout + split.stderr);
  assert.deepEqual(JSON.parse(split.stdout).modules.toSorted(), [
    "entry.mjs",
    "first.mjs",
    "second.mjs",
    "shared.mjs",
    "third.mjs",
  ]);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /"\.\/first\.mjs"[\s\S]*"\.\/second\.mjs"/);
  const original = run(fixture);
  assert.equal(original, "first\nsecond\nentry 2 3\n");
  assert.equal(run(out), original);
});
