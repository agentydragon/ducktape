import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { reporterParser } from "./reporter_parser.mjs";

const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reporter-"));
const source = path.join(root, "source");
mkdirSync(source);
const entry = "main.mjs";
const operations = path.join(root, "moves.json");
const artifact = (dir, name) => ({
  url: pathToFileURL(path.join(dir, name)).href,
  sha256: createHash("sha256")
    .update(readFileSync(path.join(dir, name)))
    .digest("hex"),
});

// Reduced reader: a registration stack identifies a file; the sampled throw
// gets a sourcemap image only when that file is registered.
async function observe(dir, adapt) {
  const { registration, requireElement } = await import(pathToFileURL(path.join(dir, entry)).href);
  const parse = adapt((stack) => {
    const [, fn, filename, line, col] = /\n {4}at ([^ ]+) \((file:.*):(\d+):(\d+)\)$/.exec(stack);
    return [{ function: fn, filename, lineno: Number(line), colno: Number(col) }];
  });
  const registry = { [registration()]: "fixture-id" };
  const byFile = new Map(Object.entries(registry).map(([stack, id]) => [parse(stack)[0].filename, id]));
  return [false, true].map((side) => {
    let error;
    try {
      requireElement(side);
    } catch (e) {
      error = e;
    }
    const [frame] = parse(error.stack);
    const id = byFile.get(frame.filename);
    return { message: error.message, frame, images: id ? [{ code_file: frame.filename, debug_id: id }] : [] };
  });
}
Error.stackTraceLimit = 1;
for (const [round, worker] of ["owner.mjs", "nested/renamed-owner.mjs"].entries()) {
  // Identical throws on one line; filename, message, function and line cannot
  // distinguish the sites. Rebuild at a different layout in the second round.
  const dir = path.join(source, String(round));
  mkdirSync(dir);
  writeFileSync(path.join(dir, "sibling.mjs"), 'export const value = "sibling";\n');
  writeFileSync(
    path.join(dir, entry),
    "\n".repeat(round * 7) +
      'const msg = "missing";\n' +
      "function registration() { return new Error().stack; }\n" +
      'function requireElement(side) { if (side === "load") return import("./sibling.mjs"); if (side) throw new Error(msg); throw new Error(msg); }\n' +
      "export { registration, requireElement };\n"
  );
  writeFileSync(
    operations,
    JSON.stringify([
      { op: "rename", module: entry, binding: "msg", to: "missingElementMessage" },
      { source: entry, target: worker, units: [0, 2] },
    ])
  );
  const out = path.join(root, "out-" + round);
  const report = JSON.parse(
    execFileSync(process.env.OPERATIONS, ["--frame-map", path.join(dir, entry), operations, out], { encoding: "utf8" })
  );
  assert.equal(report.status, "accepted");
  // The nested owner must request the same sibling from its new directory.
  writeFileSync(path.join(out, "sibling.mjs"), readFileSync(path.join(dir, "sibling.mjs")));
  const moved = await import(pathToFileURL(path.join(out, entry)).href);
  assert.equal((await moved.requireElement("load")).value, "sibling");
  assert.match(readFileSync(path.join(out, worker), "utf8"), /new Error\(missingElementMessage\)/);
  const map = report.frameMap;
  const deployment = { source: (m) => artifact(dir, m), output: (m) => artifact(out, m) };
  const run = (candidate) => observe(out, (p) => reporterParser(p, candidate, deployment));
  const baseline = await observe(dir, (p) => p);
  assert.equal(baseline[0].images.length, 1);
  assert.equal(baseline[0].frame.lineno, baseline[1].frame.lineno);
  assert.notEqual(baseline[0].frame.colno, baseline[1].frame.colno);
  assert.deepEqual(
    (await observe(out, (p) => p)).map((r) => r.images),
    [[], []]
  );
  assert.equal(map.sites.length, 3);
  assert.deepEqual(await run(map), baseline);

  const swapped = structuredClone(map);
  const [first, second] = swapped.sites.filter((site) => site.from.module === worker);
  [first.to, second.to] = [second.to, first.to];
  const wrong = await run(swapped);
  assert.deepEqual(wrong[0].images, baseline[0].images);
  assert.deepEqual(wrong[0].frame, baseline[1].frame);
  assert.notDeepEqual(wrong, baseline);
  await assert.rejects(run({ ...map, sites: [...map.sites, map.sites[0]] }), /ambiguous constructor site/);
  writeFileSync(path.join(out, worker), "\n", { flag: "a" });
  await assert.rejects(run(map), /stale frame map/);
}
