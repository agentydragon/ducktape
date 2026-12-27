import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { reporterParser } from "../../reporter_parser.mjs";
import { debundle } from "../../check_move.mjs";

const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reporter-"));
const source = path.join(root, "source");
mkdirSync(source);
const entry = "main.mjs";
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
      "function registration() { return new Error().stack; }\n" +
      'function requireElement(side) { if (side === "load") return import("./sibling.mjs"); if (side) throw new Error("missing"); throw new Error("missing"); }\n' +
      "export { registration, requireElement };\n"
  );
  const modules = path.join(dir, "modules");
  const logical = worker.slice(0, -path.extname(worker).length);
  const moduleFile = path.join(modules, "library", logical + ".yaml");
  mkdirSync(path.dirname(moduleFile), { recursive: true });
  writeFileSync(
    moduleFile,
    `imports: []\nmembers:\n  - name: findElement\n    selector: { binding: { name: requireElement, kind: function_declaration } }\n`
  );
  const config = path.join(dir, "config.yaml");
  writeFileSync(
    config,
    `main_chunk_id: main\ninputs: { root: ${JSON.stringify(dir)}, js_list_path: ${JSON.stringify(path.join(dir, "js-files.txt"))} }\nchunks:\n  main:\n    module_roots: [library]\n    unassigned_mode: { kind: inline_in_entry }\n    import_order: [${logical}]\n    imports: [{ module: ${logical} }]\nhost: { builtins: [ecmascript] }\n`
  );
  writeFileSync(path.join(dir, "js-files.txt"), "main.mjs\nsibling.mjs\n");
  const emittedWorker = "main/" + worker;
  const out = path.join(root, "out-" + round);
  const report = debundle([
    "--frame-map",
    "--spec-config",
    config,
    "--renames=on",
    "--modules-root",
    modules,
    "--chunk",
    "main=" + entry,
    path.join(dir, entry),
    out,
  ]);
  assert.equal(report.status, "accepted");
  // The nested owner must request the same sibling from its new directory.
  writeFileSync(path.join(out, "sibling.mjs"), readFileSync(path.join(dir, "sibling.mjs")));
  const moved = await import(pathToFileURL(path.join(out, entry)).href);
  assert.equal((await moved.requireElement("load")).value, "sibling");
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
  const [first, second] = swapped.sites.filter((site) => site.from.module === emittedWorker);
  [first.to, second.to] = [second.to, first.to];
  const wrong = await run(swapped);
  assert.deepEqual(wrong[0].images, baseline[0].images);
  assert.deepEqual(wrong[0].frame, baseline[1].frame);
  assert.notDeepEqual(wrong, baseline);
  await assert.rejects(run({ ...map, sites: [...map.sites, map.sites[0]] }), /ambiguous constructor site/);
  writeFileSync(path.join(out, emittedWorker), "\n", { flag: "a" });
  await assert.rejects(run(map), /stale frame map/);
}
