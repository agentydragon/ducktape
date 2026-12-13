import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";

const entry = "chunk-X4ON7R5K.js";
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle);
const source = path.join(bundle, entry);
const bytes = readFileSync(source);
assert.equal(
  createHash("sha256").update(bytes).digest("hex"),
  "385d6b35fb88d57a77c6e3b6e85fbf21cd308fc75ce139da2cf0103f414cba92"
);

// Move an independent class ahead of two subclasses in the complete chunk.
const request = path.join(process.env.TEST_TMPDIR, "move.json");
const out = path.join(process.env.TEST_TMPDIR, "split");
const target = "prefix.mjs";
writeFileSync(request, JSON.stringify([{ source: entry, target, units: [0, 1, 2, 3, 4, 5, 6, 7, 10] }]));
const run = spawnSync(process.env.OPERATIONS, ["--placement-only", source, request, out], { encoding: "utf8" });
assert.ifError(run.error);
assert.equal(run.status, 0, run.stdout + run.stderr);
const verdict = JSON.parse(run.stdout);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, "placement-only");

async function draw(root) {
  const context = vm.createContext({});
  const modules = new Map();
  function module(route) {
    if (modules.has(route)) return modules.get(route);
    assert(!route.startsWith("../") && !path.isAbsolute(route));
    const file = path.join(root, route);
    const m = new vm.SourceTextModule(readFileSync(file, "utf8"), { context, identifier: route });
    modules.set(route, m);
    return m;
  }
  const rootModule = module(entry);
  await rootModule.link((request, parent) => {
    assert(request.startsWith("./") || request.startsWith("../"), request);
    return module(path.posix.normalize(path.posix.join(path.posix.dirname(parent.identifier), request)));
  });
  await rootModule.evaluate();
  // The bundled entry exposes the Rough.js API as c.
  const rough = rootModule.namespace.c;
  const rectangle = rough.generator().rectangle(1, 2, 13, 17, { seed: 123 });
  assert.equal(rectangle.shape, "rectangle");
  assert.ok(rectangle.sets.length > 0);
  return { paths: JSON.stringify(rectangle.sets), loaded: modules.size };
}

const original = await draw(bundle);
const split = await draw(out);
assert.ok(split.loaded > 1);
assert.equal(split.paths, original.paths);
