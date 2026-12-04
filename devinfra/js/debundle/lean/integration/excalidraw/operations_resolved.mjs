// Excalidraw pilot for `operations --placements --keep-going`: feed the
// authored spec's resolved ownership to the operations CLI in one run, then
// rename the moved members. A refused owner or rename is a finding; the owner's
// units stay in their chunk. Writes `report.json` to the undeclared outputs.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

// The resolver reads chunks staged under stable IDs (`gen_inputs.py`); the
// esbuild output keeps the hashed names its imports use, so it is the graph.
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle, "missing esbuild output directory");
const jsList = process.env.EXCALIDRAW_INPUTS.split(" ").find((file) => file.endsWith("/js-files.txt"));
const original = new Map(
  readFileSync(jsList, "utf8")
    .trimEnd()
    .split("\n")
    .map((line) => line.split("\t"))
    .map(([staged, built = staged]) => [staged.replace(/\.js$/, ""), built])
);
const args = [
  "--keep-going",
  "--placements",
  process.env.PLACEMENTS,
  ...["main", "editor"].flatMap((chunk) => ["--chunk", `${chunk}=${original.get(chunk)}`]),
  path.join(bundle, "main.js"),
  path.join(process.env.TEST_TMPDIR, "split"),
];
const start = performance.now();
const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8", maxBuffer: 1 << 30 });
const elapsedMs = Math.round(performance.now() - start);
assert.ifError(result.error);
assert.equal(result.signal, null, result.stderr);
const verdict = JSON.parse(result.stdout);
const owner = ({ chunk, owner, units }) => ({ chunk, owner, units: units.length });
const isRename = ({ request }) => request.op === "rename";
const renameRefusals = verdict.refused.filter(isRename);
const refusedRenames = {};
for (const { category } of renameRefusals) refusedRenames[category] = (refusedRenames[category] ?? 0) + 1;
const report = {
  status: verdict.status,
  exitCode: result.status,
  elapsedMs,
  reason: verdict.reason,
  accepted: (verdict.moves ?? []).map(owner),
  refused: verdict.refused
    .filter((refusal) => !isRename(refusal))
    .map(({ operation, request, reason }) => ({ operation, ...owner(request), reason })),
  renames: verdict.renames ?? [],
  refusedRenames: renameRefusals.map(({ operation, request, reason, category }) => ({
    operation,
    ...request,
    category,
    reason,
  })),
};
for (const refusal of report.refused) {
  console.log(`refused ${refusal.chunk}::${refusal.owner} (${refusal.units} units): ${refusal.reason}`);
}
console.log(
  JSON.stringify({
    status: report.status,
    elapsedMs,
    accepted: report.accepted.length,
    acceptedUnits: report.accepted.reduce((sum, move) => sum + move.units, 0),
    refused: report.refused.length,
    renamed: report.renames.length,
    refusedRenames,
  })
);
writeFileSync(
  path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "report.json"),
  JSON.stringify(report, null, 2) + "\n"
);
assert.notEqual(result.status, 1, verdict.reason);
