import assert from "node:assert/strict";
import { cpSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runSpec } from "../../cli_fixture.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/getter_order");
const entry = "entry.mjs";

async function observe(dir) {
  const { answer, effects } = await import(pathToFileURL(path.join(dir, entry)));
  return { answer, effects };
}

test("advancing Promise.resolve over a borrowed Array method preserves the answer but reorders getters", async () => {
  const { out, verdict } = runSpec("getter_order", { chunks: ["provider=provider.mjs"], ecmascript: true });
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const expected = { answer: true, effects: ["length", "constructor"] };
  assert.deepEqual(await observe(fixture), expected);
  assert.deepEqual(await observe(out), expected);

  const refused = runSpec("getter_order", {
    chunks: ["provider=provider.mjs"],
    config: "reverse.yaml",
    ecmascript: true,
    expected: 1,
  }).verdict;
  assert.equal(refused.status, "rejected");
  assert.equal(refused.certificateStartup, undefined);
  assert.ok(refused.refusal.scheduleFailure, refused.reason);

  // Preload the emitted resolve phase in a fresh graph. Node caches it, so
  // importing the unchanged entry runs each initializer exactly once.
  const early = mkdtempSync(path.join(process.env.TEST_TMPDIR, "early-resolve-"));
  cpSync(out, early, { recursive: true });
  await import(pathToFileURL(path.join(early, "main", "resolve.mjs")));
  assert.deepEqual(await observe(early), { answer: true, effects: ["constructor", "length"] });
});
