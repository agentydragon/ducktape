import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { gunzipSync } from "node:zlib";
import { topLevelStatements } from "../../frontend/scope_metadata.mjs";
import { parseModule } from "../../native_js/parse_module.mjs";
import { entryGraph } from "./entry_graph.mjs";
import { smoke } from "./smoke.mjs";
import { moduleBindings } from "./acorn_bindings.mjs";
import { attribute, composeAcorn, sha256 } from "./source_ownership.mjs";

const input = path.resolve(process.argv[2]);
const prefix = input.slice(0, -4);
const json = (file) => JSON.parse(readFileSync(file));
const pin = json(new URL("./source_pins.json", import.meta.url)).acorn;
const program = parseModule(input);
const units = topLevelStatements(program);
assert.equal(sha256(program.sourceText), pin.sha256);
assert.equal(units.length, pin.units);
const map = json(prefix + ".map");
const rollup = JSON.parse(
  gunzipSync(readFileSync(new URL("./results/acorn-8.19.0-rollup-map.json.gz", import.meta.url)))
);
const home = composeAcorn(map.sourcesContent[0], rollup);
const { rows } = attribute("acorn", program.sourceText, units, map, json(prefix + ".meta.json"), (_, point) =>
  home(point)
);

// Compose the two source maps before assigning any unit. Keep the public
// export list in the entry and use first occurrence order for all moves.
const entry = "entry.mjs";
const owners = rows.map(({ classification, originals }, i) => {
  if (i === units.length - 1) {
    assert.equal(units[i].node.type, "ExportNamedDeclaration");
    return entry;
  }
  assert.equal(classification, "source_file");
  return originals[0].file + ".mjs";
});
const order = [...new Set(owners.slice(0, -1))];
const imports = new Map([...order, entry].map((owner) => [owner, new Map()]));
for (const [name, { declarations, reads, writes }] of moduleBindings(units)) {
  assert.equal(declarations.size, 1, name);
  const [definition] = declarations;
  const target = owners[definition];
  for (const i of writes) assert.equal(owners[i], target, name);
  for (const i of reads) {
    if (owners[i] === target) continue;
    const dependencies = imports.get(owners[i]);
    if (!dependencies.has(target)) dependencies.set(target, new Set());
    dependencies.get(target).add(name);
  }
}
const moves = order.map((target) => ({
  source: entry,
  target,
  units: owners.flatMap((owner, i) => (owner === target ? [i] : [])),
  importOrder: order.filter((dep) => imports.get(target).has(dep)),
}));

const tmp = process.env.TEST_TMPDIR;
const spec = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "moves.json");
const out = path.join(tmp, "out");
writeFileSync(spec, JSON.stringify(moves));
const result = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", input, spec, out], {
  encoding: "utf8",
});
assert.ifError(result.error);
const verdict = JSON.parse(result.stdout);
assert.equal(result.status, 0, verdict.reason);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, "certified-startup");
assert.equal(verdict.guarantee, "all-outcomes");
assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

const output = path.join(out, entry);
const graph = await entryGraph(output);
assert.ok(graph.modules.size > 1, "entry did not load a split");
console.log("Acorn: requested %d moves, loaded %d modules", moves.length, graph.modules.size);
const baseline = await smoke("acorn", input);
assert.ok(baseline.ok, baseline.error);
assert.deepEqual(await smoke("acorn", output), baseline);
