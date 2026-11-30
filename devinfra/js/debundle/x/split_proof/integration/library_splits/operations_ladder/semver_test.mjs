import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { replaySemver } from "./semver.mjs";

test("recover semver's constants, debug, and regex modules from the full package bundle", async () => {
  const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "semver-"));
  const { verdict } = await replaySemver(output);
  assert.equal(verdict.status, "accepted", verdict.reason);
});
