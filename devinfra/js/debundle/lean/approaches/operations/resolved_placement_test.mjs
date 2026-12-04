// Resolver export in, checked moves out: `operations --placements`.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const source = path.join(import.meta.dirname, "fixtures/resolved/source/main.js");
const placement = JSON.parse(readFileSync(process.env.PLACEMENT, "utf8"));
const tmp = process.env.TEST_TMPDIR;

function split(name, edit = (p) => p, extra = [], flags = []) {
  const file = path.join(tmp, `${name}.json`);
  writeFileSync(file, JSON.stringify(edit(structuredClone(placement))));
  const out = path.join(tmp, name);
  const result = spawnSync(
    process.env.OPERATIONS,
    [...flags, "--placements", file, "--chunk", "main=main.js", ...extra, source, out],
    { encoding: "utf8" }
  );
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  return { out, status: result.status, verdict: JSON.parse(result.stdout) };
}

// Node loads `.js` as a module only under a `"type": "module"` package scope.
async function load(dir, file) {
  writeFileSync(path.join(dir, "package.json"), '{"type":"module"}\n');
  return import(pathToFileURL(path.join(dir, file)));
}

test("one batched move per owner in import order, with derived dependency order", async () => {
  const { out, status, verdict } = split("accepted");
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.deepEqual(
    verdict.moves.map(({ owner, target, units, importOrder }) => ({ owner, target, units, importOrder })),
    [
      { owner: "geometry/size", target: "main/geometry/size.mjs", units: [0, 1], importOrder: [] },
      {
        owner: "geometry/area",
        target: "main/geometry/area.mjs",
        units: [2],
        importOrder: ["main/geometry/size.mjs"],
      },
      {
        owner: "text/describe",
        target: "main/text/describe.mjs",
        units: [4, 5],
        importOrder: ["main/geometry/area.mjs"],
      },
    ]
  );
  // Rename data reaches the verdict for the future rename operation.
  assert.deepEqual(verdict.moves[2].members, { 4: { label: "areaLabel" }, 5: { describe: "describeArea" } });

  const original = path.join(tmp, "original");
  mkdirSync(original);
  copyFileSync(source, path.join(original, "main.js"));
  const before = await load(original, "main.js");
  const after = await load(out, "main.js");
  assert.deepEqual(Object.keys(after).sort(), Object.keys(before).sort());
  assert.equal(after.describe(), before.describe());
  assert.equal(after.width, before.width);
});

test("an excluded owner's units stay in the chunk and later moves import it", () => {
  const { verdict } = split("excluded", undefined, ["--exclude", "main::geometry/area"]);
  // The back edge to `area` may be refused, but never for a wrong import list.
  assert.doesNotMatch(verdict.reason ?? "", /dependency import order/);
  assert.deepEqual(
    verdict.moves.map(({ owner, importOrder }) => [owner, importOrder]),
    [
      ["geometry/size", []],
      ["text/describe", ["main.js"]],
    ]
  );
});

function tree(dir) {
  return Object.fromEntries(
    readdirSync(dir, { recursive: true, withFileTypes: true })
      .filter((entry) => entry.isFile())
      .map((entry) => path.relative(dir, path.join(entry.parentPath, entry.name)))
      .toSorted()
      .map((file) => [file, readFileSync(path.join(dir, file), "utf8")])
  );
}

test("--keep-going leaves a refused owner in its chunk, as --exclude does", () => {
  // With `area` excluded, `describe` needs a back edge into the chunk and is refused.
  const excluded = ["--exclude", "main::geometry/area"];
  const kept = split("keep-going", undefined, excluded, ["--keep-going"]);
  assert.equal(kept.status, 2, JSON.stringify(kept.verdict));
  assert.equal(kept.verdict.status, "partial");
  assert.deepEqual(kept.verdict.accepted, [1]);
  assert.deepEqual(
    kept.verdict.refused.map(({ operation, request }) => [operation, request.owner, request.units]),
    [[2, "text/describe", [4, 5]]]
  );
  assert.deepEqual(
    kept.verdict.moves.map(({ owner }) => owner),
    ["geometry/size"]
  );
  const strict = split("keep-going-strict", undefined, [...excluded, "--exclude", "main::text/describe"]);
  assert.equal(strict.status, 0, JSON.stringify(strict.verdict));
  assert.deepEqual(kept.verdict.moves, strict.verdict.moves);
  assert.deepEqual(tree(kept.out), tree(strict.out));
});

test("refuse an export that does not identify the input", () => {
  for (const [name, edit, reason] of [
    ["digest", (p) => ({ ...p, source_sha256: "0".repeat(64) }), /source_sha256 differs/],
    ["census", (p) => ({ ...p, units: p.units.slice(1) }), /unit count differs/],
    [
      "members",
      (p) => {
        p.units[0].members = { height: "boardHeight" };
        return p;
      },
      /disagree on source unit 0: it does not declare `height`/,
    ],
  ]) {
    const { out, status, verdict } = split(name, edit);
    assert.equal(status, 1, name);
    assert.equal(verdict.status, "rejected", name);
    assert.match(verdict.reason, reason, name);
    assert.equal(existsSync(out), false, name);
  }
});
