import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { entryGraph, isolatedHost } from "./entry_graph.mjs";
import { exercise, smoke } from "./smoke.mjs";

const input = path.resolve(process.argv[2]);
const library = path.basename(input, ".mjs");
const spec = path.join(import.meta.dirname, library);
const out = path.join(process.env.TEST_TMPDIR, "split");
const baseline = await smoke(library, input);
assert.ok(baseline.ok, baseline.error);

const recipes = {
  acorn: { moduleName: "whitespace", names: ["isNewLine", "nextLineBreak"], aliases: ["isNewLine"] },
  lodash: { moduleName: "array", names: ["arrayMap", "baseSlice"], aliases: [] },
  semver: {
    moduleName: "commonjs",
    names: [
      "__commonJS",
      "__create",
      "__defProp",
      "__getOwnPropDesc",
      "__getOwnPropNames",
      "__getProtoOf",
      "__hasOwnProp",
    ],
    aliases: [],
  },
  zod: { moduleName: "format", names: ["joinValues", "stringifyPrimitive"], aliases: [] },
};
const { moduleName, names, aliases } = recipes[library];
const target = `main/${moduleName}.mjs`;
const original = await entryGraph(input);
assert.deepEqual(exercise(library, original.api), baseline.value);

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

const entry = path.join(out, path.basename(input));
const verdict = JSON.parse(run.stdout);
if (!preview) {
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, level: "all-outcomes", coverage: "covered" }]);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
}
assert.deepEqual(
  verdict.moves.map((m) => m.target),
  [target]
);
assert.deepEqual(Object.values(verdict.moves[0].members).flatMap(Object.keys).sort(), names);

function checkLinks({ api, modules }) {
  const moved = modules.get(target);
  assert.ok(moved, `entry did not load ${target}`);
  assert.deepEqual([...modules.keys()], [path.basename(input), target]);
  assert.deepEqual(Object.keys(moved.namespace), names);
  assert.deepEqual(
    names.filter((name) => Object.hasOwn(api, name)),
    aliases
  );
  for (const name of aliases) assert.equal(api[name], moved.namespace[name], name);
}
const graph = await entryGraph(entry);
checkLinks(graph);
assert.deepEqual(Object.keys(graph.api), Object.keys(original.api));
assert.deepEqual(exercise(library, graph.api), baseline.value);
assert.deepEqual(await smoke(library, entry), baseline);

// A copy of the original entry passes API comparison even if it never loads the new module.
const control = path.join(process.env.TEST_TMPDIR, "control");
mkdirSync(path.join(control, "main"), { recursive: true });
const copy = path.join(control, path.basename(input));
copyFileSync(input, copy);
copyFileSync(path.join(out, target), path.join(control, target));
const detached = await entryGraph(copy);
assert.deepEqual(exercise(library, detached.api), baseline.value);
assert.throws(() => checkLinks(detached), /entry did not load/);

// Perturb only the control. Prove that even the private bindings are actually
// called by entry initialization or by the public API exercises.
copyFileSync(entry, copy);
for (const name of names) {
  writeFileSync(
    path.join(control, target),
    graph.sources.get(target) +
      `
${name} = () => { throw new Error("called ${name}"); };
`
  );
  await assert.rejects(async () => exercise(library, (await entryGraph(copy)).api), { message: `called ${name}` });
}
