import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { replaySemver } from "./semver.mjs";

test("recover every bundled semver implementation file at its upstream path", async () => {
  const output = mkdtempSync(path.join(process.env.TEST_TMPDIR, "semver-"));
  const { verdict, out, checkImports } = await replaySemver(output);
  assert.equal(verdict.status, "accepted", verdict.reason);

  // The retained import contributes no local binding. Comparing only
  // named imports or executable statements would miss its removal.
  const { body, sourceText } = parseModule(path.join(out, "entry.mjs"));
  const bare = body.find((n) => n.type === "ImportDeclaration" && n.specifiers.length === 0);
  assert(bare);
  const changed = path.join(output, "missing-request.mjs");
  writeFileSync(changed, sourceText.slice(0, bare.start) + sourceText.slice(bare.end));
  const parsed = parseModule(changed);
  assert.throws(() => checkImports("entry.mjs", parsed), /import order: entry.mjs/);
});
