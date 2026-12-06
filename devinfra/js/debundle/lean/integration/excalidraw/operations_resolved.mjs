// Excalidraw Operations run: resolve the authored spec in-process, then
// rename the moved members. The owners are checked as one batch; if it is
// refused, one at a time. A refused owner or rename is a finding; the owner's
// units stay in their chunk. Test arguments (`--test_arg`) are passed to the
// CLI: `--sequential` and `--exclude CHUNK::OWNER` are resolution options;
// anything else is a leading flag, for example `--host-promise ID`. The targets pass
// `--host-promise standard-globals --host-promise import-meta-absent-env`.
// Writes `report.json` to the undeclared outputs.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { parse as parseYaml } from "yaml";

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
const specFiles = process.env.EXCALIDRAW_SPEC_FILES.split(" ").map((file) => path.resolve(file));
const specConfig = process.env.EXCALIDRAW_INPUTS.split(" ").find((file) => file.endsWith("/config.yaml"));
assert(specConfig, "missing generated authoring config");
const config = parseYaml(readFileSync(specConfig, "utf8"));
const specTemplate = specFiles.find((file) => file.endsWith("/spec/config_template.yaml"));
assert(specTemplate, "missing authored config template");
const modulesRoot = path.join(path.dirname(specTemplate), "modules");
const configured = Object.entries(config.import_order ?? {}).flatMap(([chunk, owners]) =>
  owners.map((owner) => ({ chunk, owner }))
);
const configuredSet = new Set(configured.map(({ chunk, owner }) => `${chunk}::${owner}`));
const withoutModuleFile = configured.find(({ chunk, owner }) => {
  const root = config.module_roots?.[chunk] ?? "";
  return !existsSync(path.join(modulesRoot, root, `${owner}.yaml`));
});
assert(withoutModuleFile, "expected a configured owner without a module file");
let subset = null;
let subsetPath = null;
const resolvedOptions = [];
if (process.env.SELECT_DEPLOYMENT_SMOKE_SUBSET) {
  subsetPath = specFiles.find((file) => file.endsWith("/deployment_smoke_subset.json"));
  assert(subsetPath, "missing deployment smoke subset");
  subset = JSON.parse(readFileSync(subsetPath, "utf8"));
  const selected = new Set(subset.modules.map(({ chunk, module }) => `${chunk}::${module}`));
  for (const owner of selected) assert(configuredSet.has(owner), `subset owner absent from import_order: ${owner}`);
  assert(!selected.has(`${withoutModuleFile.chunk}::${withoutModuleFile.owner}`));
  resolvedOptions.push("--ownership-subset", subsetPath);
}
const leading = [];
for (let i = 2; i < process.argv.length; i++) {
  const arg = process.argv[i];
  if (arg === "--sequential") resolvedOptions.push(arg);
  else if (arg === "--exclude") resolvedOptions.push(arg, process.argv[++i]);
  else leading.push(arg);
}
const args = [
  "--keep-going",
  ...leading,
  "--spec-config",
  specConfig,
  "--modules-root",
  modulesRoot,
  ...resolvedOptions,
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
// A rejected invocation (for example an unknown flag) has no per-operation outcomes.
assert(verdict.refused, verdict.reason);
const owner = ({ chunk, owner, units }) => ({ chunk, owner, units: units.length });
const isRename = ({ request }) => request.op === "rename";
const renameRefusals = verdict.refused.filter(isRename);
const refusedRenames = {};
for (const { category } of renameRefusals) refusedRenames[category] = (refusedRenames[category] ?? 0) + 1;
const report = {
  status: verdict.status,
  hostPromises: verdict.hostPromises?.map(({ id, impliedBy }) => (impliedBy ? `${id} (implied by ${impliedBy})` : id)),
  exitCode: result.status,
  elapsedMs,
  reason: verdict.reason,
  batchRefusal: verdict.batchRefusal,
  // Accepted moves and the guarantee levels of their checks are in the same order.
  accepted: (verdict.moves ?? []).map((move, i) => ({
    ...owner(move),
    level: verdict.guarantees?.[i]?.level,
    coverage: verdict.guarantees?.[i]?.coverage,
  })),
  guarantee: verdict.guarantee,
  reference: verdict.reference,
  // A refused run of owners is one refusal whose request lists its `moves`.
  refused: verdict.refused
    .filter((refusal) => !isRename(refusal))
    .flatMap(({ operation, request, reason, missingDependencies }) =>
      (request.moves ?? [request]).map((move) => ({ operation, ...owner(move), reason, missingDependencies }))
    ),
  renames: verdict.renames ?? [],
  refusedRenames: renameRefusals.map(({ operation, request, reason, category }) => ({
    operation,
    ...request,
    category,
    reason,
  })),
};
if (report.batchRefusal) {
  const { implicated, reason } = report.batchRefusal;
  console.log(`batch refused, implicating moves ${JSON.stringify(implicated)}: ${reason}`);
}
for (const refusal of report.refused) {
  console.log(`refused ${refusal.chunk}::${refusal.owner} (${refusal.units} units): ${refusal.reason}`);
}
// Back-edge refusals by why the binding stayed in its chunk (README § No back edges).
const backEdges = {};
for (const { missingDependencies = [] } of report.refused) {
  for (const { status } of missingDependencies) backEdges[status] = (backEdges[status] ?? 0) + 1;
}
const backEdgeOwners = report.refused.filter(({ missingDependencies }) => missingDependencies).length;
console.log(
  JSON.stringify({
    status: report.status,
    hostPromises: report.hostPromises,
    elapsedMs,
    accepted: report.accepted.length,
    acceptedUnits: report.accepted.reduce((sum, move) => sum + move.units, 0),
    guarantee: report.guarantee,
    levels: Object.fromEntries(
      Object.entries(Object.groupBy(report.accepted, ({ level }) => level)).map(([level, moves]) => [
        level,
        moves.length,
      ])
    ),
    coverage: Object.fromEntries(
      Object.entries(Object.groupBy(report.accepted, ({ coverage }) => coverage)).map(([coverage, moves]) => [
        coverage,
        moves.length,
      ])
    ),
    reference: report.reference,
    refused: report.refused.length,
    renamed: report.renames.length,
    refusedRenames,
    backEdgeOwners,
    backEdges,
  })
);
writeFileSync(
  path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "report.json"),
  JSON.stringify(report, null, 2) + "\n"
);
assert.notEqual(result.status, 1, verdict.reason);
if (process.env.SELECT_DEPLOYMENT_SMOKE_SUBSET) {
  assert.equal(report.accepted.length, subset.modules.length);
  assert.equal(
    report.accepted.reduce((sum, move) => sum + move.units, 0),
    366
  );
  assert.equal(report.refused.length, 0);
}
assert(
  !report.accepted.some((move) => move.chunk === withoutModuleFile.chunk && move.owner === withoutModuleFile.owner),
  "configured owner without a module file unexpectedly produced a move"
);
