// Run the complete authored graph and retain the verdict for diagnostics.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { parse, stringify } from "yaml";
import { readChunkPaths } from "./chunk_paths.mjs";

// Operations reads chunks staged under stable IDs (`gen_inputs.py`); the
// esbuild output keeps the hashed names its imports use, so it is the graph.
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle, "missing esbuild output directory");
const original = readChunkPaths(process.env.EXCALIDRAW_INPUTS);
const specFiles = process.env.EXCALIDRAW_SPEC_FILES.split(" ").map((file) => path.resolve(file));
const specConfig = process.env.EXCALIDRAW_INPUTS.split(" ").find((file) => file.endsWith("/config.yaml"));
assert(specConfig, "missing generated authoring config");
const specTemplate = specFiles.find((file) => file.endsWith("/spec/config_template.yaml"));
assert(specTemplate, "missing authored config template");
const modulesRoot = path.join(path.dirname(specTemplate), "modules");

const config = parse(readFileSync(specConfig, "utf8"));
const pin = JSON.parse(readFileSync(new URL("./operations_accepted_placements.json", import.meta.url), "utf8"));
function exercise(count, main, expected) {
  const promises = expected.promises ?? [];
  const suffix = count + "-" + main + (promises.length ? "-assuming" : "");
  const output = path.join(process.env.TEST_TMPDIR, "split-" + suffix);
  const extra = [];
  const scenario = structuredClone(config);
  const keep = new Set(scenario.import_order.editor.slice(0, count));
  const front = new Set(scenario.import_order.main.slice(0, main));
  scenario.import_order.main = [...front];
  scenario.import_order.editor = [...keep];
  scenario.chunk_imports.editor = scenario.chunk_imports.editor.filter((row) => row.chunk || keep.has(row.module));
  scenario.chunk_imports.main = scenario.chunk_imports.main.filter((row) =>
    row.chunk ? !row.module || keep.has(row.module) : front.has(row.module)
  );
  const reduced = path.join(process.env.TEST_TMPDIR, "reduced.yaml");
  writeFileSync(reduced, stringify(scenario));
  const files = specFiles.filter((f) => {
    if (!f.startsWith(modulesRoot + "/")) return false;
    const name = f.slice(modulesRoot.length + 1, -5).toLowerCase();
    return (
      (!name.startsWith("main/") || front.has(name.slice(5))) &&
      (!name.startsWith("editor/") || keep.has(name.slice(7)))
    );
  });
  const manifest = path.join(process.env.TEST_TMPDIR, "files.json");
  writeFileSync(manifest, JSON.stringify(files));
  extra.push("--modules-manifest", manifest);
  const args = [
    "--equivalence-only",
    ...promises.flatMap((id) => ["--host-promise", id]),
    "--renames=on",
    "--report-exchanges",
    "--spec-config",
    reduced,
    "--modules-root",
    modulesRoot,
    ...extra,
    ...Array.from(new Set(Object.values(parse(readFileSync(specTemplate, "utf8")).module_roots))).flatMap((chunk) => [
      "--chunk",
      `${chunk}=${original.get(chunk)}`,
    ]),
    path.join(bundle, "main.js"),
    output,
  ];
  const start = performance.now();
  const result = spawnSync(process.env.DEBUNDLE, args, { encoding: "utf8", maxBuffer: 1 << 30 });
  const elapsedMs = Math.round(performance.now() - start);
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  const verdict = JSON.parse(result.stdout);
  writeFileSync(path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "verdict-" + suffix + ".json"), result.stdout);
  const units = verdict.moves?.reduce((n, r) => n + r.units.length, 0);
  console.log({
    count,
    main,
    elapsedMs,
    status: verdict.status,
    owners: verdict.moves?.length,
    units,
    guarantee: verdict.guarantee,
    reason: verdict.reason?.slice(0, 180),
  });
  assert.equal(verdict.mode, "equivalence-only");
  assert.equal(verdict.moves?.length, expected.owners);
  if (expected.reason) {
    assert.equal(result.status, 1);
    assert.match(verdict.reason, expected.reason);
    assert.equal(existsSync(output), false);
    if (expected.exchange) {
      console.log("First exchange", verdict.allOutcomesFailure?.exchangeInventory?.refusals?.[0]);
      assert.equal(verdict.guarantee, "up-to-stop");
      assert.deepEqual(verdict.allOutcomesFailure.exchangeInventory.refusals[0], expected.exchange);
    }
    return;
  }
  assert.equal(result.status, 0, verdict.reason);
  assert.equal(units, expected.units);
  assert.deepEqual(
    (verdict.hostPromises ?? []).filter((row) => !row.impliedBy).map((row) => row.id),
    promises
  );
  assert.equal(verdict.guarantee, expected.guarantee);
  assert(!("reference" in verdict));
  assert(!("certificateStartup" in verdict));
  assert(existsSync(path.join(output, "main.js")));
  const order = (a, b) => a.chunk.localeCompare(b.chunk) || a.owner.localeCompare(b.owner);
  const wanted = pin.filter(
    ({ chunk, owner }) => (chunk !== "main" || front.has(owner)) && (chunk !== "editor" || keep.has(owner))
  );
  assert.deepEqual(
    verdict.moves.map(({ chunk, owner, units }) => ({ chunk, owner, units })).sort(order),
    wanted.sort(order)
  );
}
// Keep all bundle inputs. Vary only the requested placements.
const browser = process.argv.includes("--browser");
if (!browser) {
  exercise(112, 0, { owners: 141, units: 1655, guarantee: "all-outcomes" });
  exercise(112, 251, { owners: 392, reason: /unit 23 uses import/ });
}
// Jotai and Zustand read `import.meta.env`, which a page leaves undefined.
// Later statements such as `new Map` need the built-ins to be the standard ones.
exercise(112, 251, {
  owners: 392,
  units: 2816,
  guarantee: "up-to-stop",
  promises: ["ecmascript", "import-meta-absent-env"],
});
