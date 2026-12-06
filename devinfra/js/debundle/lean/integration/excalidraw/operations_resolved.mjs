// Excalidraw pilot for `operations --placements --keep-going`: feed the
// authored spec's resolved ownership to the operations CLI in one run, then
// rename the moved members. The owners are checked as one batch; if it is
// refused, one at a time. A refused owner or rename is a finding; the owner's
// units stay in their chunk. Test arguments (`--test_arg`) are passed to the
// CLI: `--sequential` (skip the batch) and `--exclude CHUNK::OWNER` (leave an
// owner in its chunk) after `--placements`, anything else as leading flags,
// for example `--host-promise ID`. The targets pass
// `--host-promise standard-globals --host-promise import-meta-absent-env`.
// Writes `report.json` to the undeclared outputs.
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
// A resolver rule may also emit its canonical (unselected) view; pass only the selected one.
const placements = process.env.PLACEMENTS.split(" ").filter((file) => !path.basename(file).startsWith("canonical_"));
assert.equal(placements.length, 1, process.env.PLACEMENTS);
const entry = path.join(bundle, "main.js");
const output = path.join(process.env.TEST_TMPDIR, "split");
const diagnostics = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
const leading = [];
const resolvedOptions = [];
for (let i = 2; i < process.argv.length; i++) {
  const arg = process.argv[i];
  if (arg === "--sequential") resolvedOptions.push(arg);
  else if (arg === "--exclude") resolvedOptions.push(arg, process.argv[++i]);
  else leading.push(arg);
}
const args = [
  "--keep-going",
  ...leading,
  "--placements",
  placements[0],
  ...resolvedOptions,
  ...["main", "editor"].flatMap((chunk) => ["--chunk", `${chunk}=${original.get(chunk)}`]),
  entry,
  output,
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
writeFileSync(path.join(diagnostics, "report.json"), JSON.stringify(report, null, 2) + "\n");
assert.notEqual(result.status, 1, verdict.reason);

if (process.env.EDITOR_INIT_RUNNER) {
  // Pin the original accepted owner groups and their exact source ordinals. The full spec
  // contains other proposals that may be refused, so a partial CLI verdict is expected.
  const expected = JSON.parse(readFileSync(new URL("operations_accepted_placements.json", import.meta.url), "utf8"));
  const ownerKey = ({ chunk, owner }) => `${chunk}::${owner}`;
  const accepted = (moves) =>
    moves
      .map((move) => [ownerKey(move), [...move.units].sort((a, b) => a - b)])
      .sort(([left], [right]) => left.localeCompare(right));
  assert.deepEqual(accepted(verdict.moves), accepted(expected));

  // Reparse both graphs from disk, including all static providers. The CLI's default
  // reference world stops on the first opaque provider and cannot supply this evidence.
  const evaluate = (file, label) => {
    const run = spawnSync(process.env.EDITOR_INIT_RUNNER, [file], { encoding: "utf8", maxBuffer: 1 << 24 });
    assert.ifError(run.error);
    writeFileSync(path.join(diagnostics, `${label}-init.json`), run.stdout);
    assert.equal(run.status, 0, `${label} initialization runner failed: ${run.stderr}`);
    return JSON.parse(run.stdout);
  };
  const sourceRun = evaluate(entry, "original");
  const emittedRun = evaluate(path.join(output, "main.js"), "emitted");
  assert.equal(sourceRun.end, "normal", "original initialization did not complete (original-init.json)");
  assert.equal(emittedRun.end, "normal", "emitted initialization did not complete (emitted-init.json)");

  for (const move of verdict.moves) {
    const sourceUnits = sourceRun.evaluated[move.source] ?? [];
    for (const unit of move.units) {
      assert(sourceUnits.includes(unit), `${ownerKey(move)} did not execute ${move.source}#${unit}`);
    }
    assert.equal(emittedRun.evaluated[move.target]?.length, move.units.length, `${move.target} coverage`);
  }
  assert(Array.isArray(sourceRun.output), "missing initialization output trace");
  assert.deepEqual(emittedRun.output, sourceRun.output);
}
