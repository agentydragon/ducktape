import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, writeFileSync } from "node:fs";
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
  zod: { errorRealm: "node", moduleName: "format", names: ["joinValues", "stringifyPrimitive"], aliases: [] },
};
const { moduleName, names, aliases, errorRealm } = recipes[library];
const target = `main/${moduleName}.mjs`;
const load = (file) => entryGraph(file, { errorRealm });
const original = await load(input);
assert.deepEqual(exercise(library, original.api), baseline.value);

function split(flags, output, status) {
  const run = spawnSync(
    process.env.OPERATIONS,
    [
      ...flags,
      "--spec-config",
      path.join(spec, "config.yaml"),
      "--modules-root",
      path.join(spec, "modules"),
      "--chunk",
      `main=${library}.mjs`,
      input,
      output,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, status, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

if (library === "zod") {
  const strict = path.join(process.env.TEST_TMPDIR, "certified");
  const refusal = split([...isolatedHost, "--reference-error-realm", errorRealm], strict, 1);
  assert.equal(refusal.mode, "certified-startup");
  assert.equal(refusal.status, "rejected");
  assert.equal(refusal.referenceErrorRealm, errorRealm);
  assert.equal(refusal.guarantee, "all-outcomes");
  assert.deepEqual(
    refusal.moves.map(({ target, units }) => [target, units]),
    [[target, [17, 54]]]
  );
  assert.equal(refusal.reference.end, "stopped");
  assert.equal(refusal.reference.position, 57);
  assert.equal(refusal.reference.reason, "unimplemented host function %BigInt%");
  assert.equal(refusal.certificateStartup, undefined);
  assert.equal(existsSync(strict), false);
}

// Zod's positive entry/API checks still exercise the placement preview.
// They do not establish startup for the strict run above.
const preview = library === "lodash" || library === "zod";
const flags = library === "semver" ? isolatedHost : ["--host-promise", "ecmascript"];
const verdict = split(preview ? ["--placement-only"] : flags, out, 0);
const entry = path.join(out, path.basename(input));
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

if (library === "zod") {
  assert.equal(verdict.mode, "placement-only");
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(verdict.moves[0].units, [17, 54]);
}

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
const graph = await load(entry);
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
const detached = await load(copy);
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
  await assert.rejects(async () => exercise(library, (await load(copy)).api), { message: `called ${name}` });
}
