import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdtempSync, readdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

const text =
  "const glyph = '🙂';\nconst base = 3, value = base + 1;\nconst existing = 7;\nexport { value, existing };\n";
const expectedDigest = createHash("sha256").update(text).digest("hex");

function discover(overrides = {}) {
  const work = mkdtempSync(path.join(process.env.TEST_TMPDIR, "extraction-discovery-"));
  const entry = path.join(work, "main.mjs");
  const placement = path.join(work, "placement.json");
  const request = path.join(work, "request.json");
  writeFileSync(entry, text);
  writeFileSync(
    placement,
    JSON.stringify({
      chunk_id: "main",
      source_sha256: expectedDigest,
      import_order: ["existing"],
      units: Array.from({ length: 5 }, (_, ordinal) => ({ ordinal, owner: ordinal === 3 ? "existing" : null })),
    })
  );
  writeFileSync(
    request,
    JSON.stringify({ chunk: "main", start: 1, stop: 4, seed: 2, target: "extra.mjs", limit: 8, ...overrides })
  );
  const result = spawnSync(
    process.env.OPERATIONS,
    ["--placements", placement, "--chunk", "main=main.mjs", "--discover", request, entry],
    { encoding: "utf8" }
  );
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  return { status: result.status, verdict: JSON.parse(result.stdout), files: readdirSync(work).sort() };
}

test("try a dependency group after a refused singleton, counting original bytes", () => {
  const { status, verdict, files } = discover();
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.status, "discovered");
  assert.deepEqual(files, ["main.mjs", "placement.json", "request.json"]);
  const { candidates, exhausted, range, sourceSha256 } = verdict.discovery;
  assert.equal(sourceSha256, expectedDigest);
  assert.deepEqual(range, [1, 3]);
  assert.equal(exhausted, true);
  assert.deepEqual(
    candidates.map(({ units }) => units),
    [[2], [1, 2]]
  );
  assert.deepEqual(
    candidates[0].refusal.missingDependencies.map(({ binding, status }) => [binding, status]),
    [["base", "unclaimed"]]
  );
  assert.equal(typeof candidates[1].guarantee, "string");
  assert.deepEqual(candidates[1].operation.imports["main.mjs"], ["main/existing.mjs", "extra.mjs"]);
  const bytes = Buffer.from(text);
  const parts = candidates[1].byteSpans.map(([start, stop]) => bytes.subarray(start, stop).toString());
  assert.deepEqual(parts, ["base = 3", "value = base + 1"]);
  assert.equal(candidates[1].sourceBytes, Buffer.byteLength(parts.join("")));
});

test("report a truncated search and reject an already claimed seed", () => {
  const truncated = discover({ limit: 1 });
  assert.equal(truncated.status, 0, JSON.stringify(truncated.verdict));
  assert.equal(truncated.verdict.discovery.exhausted, false);
  assert.equal(truncated.verdict.discovery.candidates.length, 1);
  const claimed = discover({ seed: 3 });
  assert.equal(claimed.status, 1, JSON.stringify(claimed.verdict));
  assert.match(claimed.verdict.reason, /unclaimed executable unit/);
});
