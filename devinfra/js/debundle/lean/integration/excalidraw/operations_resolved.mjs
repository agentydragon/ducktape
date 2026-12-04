// Excalidraw pilot for `operations --placements`: feed the authored spec's
// resolved ownership to the operations CLI. A refused operation is a finding:
// leave that owner's units in their chunk and rerun, until the remaining moves
// are accepted. Writes `report.json` to the undeclared outputs.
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
const bindings = ["main", "editor"].flatMap((chunk) => ["--chunk", `${chunk}=${original.get(chunk)}`]);
const excluded = [];
const runs = [];
for (;;) {
  const out = path.join(process.env.TEST_TMPDIR, `split-${runs.length}`);
  const args = [
    "--placements",
    process.env.PLACEMENTS,
    ...bindings,
    ...excluded.flatMap((owner) => ["--exclude", owner]),
    path.join(bundle, "main.js"),
    out,
  ];
  const start = performance.now();
  const result = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8", maxBuffer: 1 << 30 });
  const elapsedMs = Math.round(performance.now() - start);
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  const verdict = JSON.parse(result.stdout);
  const run = { elapsedMs, moves: verdict.moves?.length ?? 0, status: verdict.status };
  runs.push(run);
  console.log(JSON.stringify({ run: runs.length, excluded: excluded.length, ...run }));
  if (verdict.status === "accepted") {
    run.units = verdict.moves.reduce((sum, move) => sum + move.units.length, 0);
    break;
  }
  const refused = /^operation (\d+): ([\s\S]*)$/.exec(verdict.reason);
  if (!refused || !verdict.moves) {
    run.reason = verdict.reason;
    console.log(`  refused the whole run: ${verdict.reason}`);
    break;
  }
  const move = verdict.moves[Number(refused[1]) - 1];
  Object.assign(run, {
    operation: Number(refused[1]),
    chunk: move.chunk,
    owner: move.owner,
    units: move.units.length,
    reason: refused[2],
  });
  console.log(`  refused ${move.chunk}::${move.owner} (${move.units.length} units): ${refused[2]}`);
  excluded.push(`${move.chunk}::${move.owner}`);
}
writeFileSync(
  path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "report.json"),
  JSON.stringify({ excluded, runs }, null, 2) + "\n"
);
