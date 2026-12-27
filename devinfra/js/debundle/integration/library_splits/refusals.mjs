import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { parse as parseJS } from "acorn";
import { parse, stringify } from "yaml";
import { runSplit } from "./operations_ladder/replay.mjs";
import { smoke } from "./smoke.mjs";

const input = path.resolve(process.argv[2]);
const library = path.basename(input, ".min.mjs");
const spec = path.join(import.meta.dirname, library);
const temp = process.env.TEST_TMPDIR;
const out = path.join(temp, "split");
const renames = library !== "zod";
const baseline = runSplit(["--equivalence-only"], spec, input, out, { renames });
assert.equal(baseline.status, "accepted", baseline.reason);
assert.equal(baseline.guarantee, "all_outcomes");
const original = await smoke(library, input);
assert.ok(original.ok, original.error);
assert.deepEqual(await smoke(library, path.join(out, path.basename(input))), original);

const config = parse(readFileSync(path.join(spec, "config.yaml"), "utf8"));
// Keep the owners and their dependencies fixed. Change just the entry requests.
const batch = [];
const { imports } = config.chunks.main;
for (let i = 1; i < imports.length; ++i) {
  const file = path.join(temp, `${i}.yaml`);
  const trial = structuredClone(config);
  trial.chunks.main.imports.splice(i - 1, 2, imports[i], imports[i - 1]);
  writeFileSync(file, stringify(trial, { lineWidth: 0 }));
  batch.push([
    "--spec-config",
    file,
    "--modules-root",
    path.join(spec, "modules"),
    "--chunk",
    `main=${path.basename(input)}`,
  ]);
}
const layouts = path.join(temp, "layouts.json");
writeFileSync(layouts, JSON.stringify(batch));
const run = spawnSync(
  process.env.DEBUNDLE,
  ["--equivalence-only", renames ? "--renames=on" : "--renames=off", "--trial-batch", layouts, input],
  { encoding: "utf8", maxBuffer: 64 << 20 }
);
assert.ifError(run.error);
const rows = run.stdout
  .trim()
  .split("\n")
  .map((line) => JSON.parse(line));
assert.equal(rows.length, batch.length, run.stderr);
assert.equal(run.status, rows.some((row) => row.status === "rejected") ? 1 : 0, run.stderr);

// The verdict names the statement, not the failing interpreter step. Classify
// its initializer or expression without descending into unevaluated code.
const source = readFileSync(input, "utf8");
const { body } = parseJS(source, { ecmaVersion: "latest", sourceType: "module" });
const units = body.flatMap((stmt) => stmt.declarations ?? [stmt]);
function construct([start, end]) {
  const node = units.find(
    (u) => Buffer.byteLength(source.slice(0, u.start)) === start && Buffer.byteLength(source.slice(0, u.end)) === end
  );
  assert.ok(node, `no top-level unit at ${start}:${end}`);
  const expr = node.type === "VariableDeclarator" ? node.init : (node.expression ?? node);
  if (expr.type === "ObjectExpression" && expr.properties.some((p) => p.value?.type === "NewExpression")) {
    return "object with new";
  }
  return expr.type;
}

const counts = {};
const stops = new Map();
for (const row of rows) {
  const failure = row.refusal?.scheduleFailure;
  if (!failure) assert.equal(row.status, "provisional", row.reason);
  const why = failure?.why ?? row.status;
  counts[why] = (counts[why] ?? 0) + 1;
  if (!failure) continue;
  for (const stop of [failure.original, failure.candidate]) {
    if (!stop) continue;
    const { unit, obstacle } = stop;
    const { range } = failure.units.find((u) => u.id === unit).source;
    const reason = obstacle === "unsummarized" ? construct(range) : obstacle;
    const sites = stops.get(reason) ?? new Set();
    sites.add(range.join(":"));
    stops.set(reason, sites);
  }
}
console.log(library, baseline.status, counts);
for (const [reason, sites] of stops) console.log(reason, sites.size, [...sites].join(" "));
