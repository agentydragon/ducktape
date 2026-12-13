import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import path from "node:path";
import { entryGraph, isolatedHost } from "./entry_graph.mjs";
import { smoke } from "./smoke.mjs";

const input = path.resolve(process.argv[2]);
const library = path.basename(input, ".mjs");
const spec = path.join(import.meta.dirname, library);
const out = path.join(process.env.TEST_TMPDIR, "split");
const baseline = await smoke(library, input);
assert.ok(baseline.ok, baseline.error);

// These rungs currently exercise placement previews, not certified startup.
const preview = library === "lodash" || library === "zod";
const flags = library === "semver" ? isolatedHost : ["--host-promise", "ecmascript"];
const run = spawnSync(
  process.env.OPERATIONS,
  [
    ...(preview ? ["--placement-only"] : flags),
    "--spec-config",
    path.join(spec, "config.yaml"),
    "--modules-root",
    path.join(spec, "modules"),
    "--chunk",
    `main=${library}.mjs`,
    input,
    out,
  ],
  { encoding: "utf8" }
);
assert.ifError(run.error);
assert.equal(run.status, 0, run.stdout + run.stderr);
const verdict = JSON.parse(run.stdout);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, preview ? "placement-only" : "certified-startup");
if (!preview) {
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
}

const entry = path.join(out, path.basename(input));
const graph = await entryGraph(entry);
assert.ok(graph.modules.size > 1, "entry did not load a split");
assert.deepEqual(await smoke(library, entry), baseline);
