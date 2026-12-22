import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

// Move first and second together past an earlier closure and an allocation.
// Both exported readers return 1 with or without the earlier capture.
function split(earlier, allocation, expectedStatus) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "strength-"));
  const entry = path.join(root, "entry.mjs");
  const ops = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    `
    const earlier = () => ${earlier};
    const table = ${allocation};
    const first = () => second();
    const second = () => 1;
    export { earlier, first };
  `
  );
  writeFileSync(
    ops,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "readers.mjs",
        units: [2, 3],
        importOrder: [],
        imports: { "entry.mjs": ["readers.mjs"] },
      },
    ])
  );
  const child = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, ops, out], {
    encoding: "utf8",
  });
  assert.ifError(child.error);
  assert.equal(child.status, expectedStatus, child.stdout + child.stderr);
  const verdict = JSON.parse(child.stdout);
  assert.equal(verdict.reference.end, "normal");
  return { entry, out, verdict };
}

// The forward rotation with a capture yields endings. A stronger search
// may prove up-to-stop instead. Both still require strict refusal.
for (const [label, earlier, strengths] of [
  ["with an earlier capture", "second()", ["endings", "up-to-stop"]],
  ["without an earlier capture", "1", ["up-to-stop"]],
]) {
  test(`normal reference startup cannot certify a weaker layout ${label}`, () => {
    const { out, verdict } = split(earlier, "new WeakMap([])", 1);
    assert.equal(verdict.status, "rejected");
    assert.ok(strengths.includes(verdict.guarantee), verdict.guarantee);
    assert.match(verdict.reason, /startup requires all-outcomes equivalence/);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  });
}

test("the same capture and move certify across a literal allocation", async () => {
  const { entry, out, verdict } = split("second()", "[]", 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal(existsSync(path.join(out, "readers.mjs")), true);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const { earlier, first } = await import(pathToFileURL(file));
    assert.equal(earlier(), 1);
    assert.equal(first(), 1);
  }
});
