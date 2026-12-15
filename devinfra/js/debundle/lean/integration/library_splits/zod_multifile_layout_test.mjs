import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import path from "node:path";
import { entryGraph } from "./entry_graph.mjs";

const zodHost = [
  "--host-promise",
  "ecmascript",
  "--host-promise",
  "ecmascript-global",
  "--host-promise",
  "native-object-freeze",
  "--reference-error-realm",
  "node",
  "--reference-string-compilation",
  "--reference-absent-global",
  "navigator",
  ...["__zod_globalConfig", "__zod_globalRegistry"].flatMap((key) => ["--reference-fresh-global", key]),
];

const input = path.resolve(process.argv[2]);
const spec = path.join(import.meta.dirname, "zod", "multifile");
const out = path.join(process.env.TEST_TMPDIR, "zod-multifile");
const run = spawnSync(
  process.env.OPERATIONS,
  [
    ...zodHost,
    "--spec-config",
    path.join(spec, "config.yaml"),
    "--modules-root",
    path.join(spec, "modules"),
    "--chunk",
    `main=${path.basename(input)}`,
    input,
    out,
  ],
  { encoding: "utf8" }
);
assert.ifError(run.error);
assert.equal(run.status, 0, run.stdout + run.stderr);
const verdict = JSON.parse(run.stdout);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, "certified-startup");
assert.equal(verdict.guarantee, "all-outcomes");
assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
assert.equal(verdict.reference.end, "normal");
assert.equal(verdict.referenceErrorRealm, "node");
assert.equal(verdict.referenceStringCompilation, true);
assert.deepEqual(verdict.referenceFreshGlobals, ["__zod_globalConfig", "__zod_globalRegistry"]);
assert.deepEqual(verdict.referenceAbsentGlobals, ["navigator"]);

const movedGroups = {
  "main/format.mjs": ["joinValues", "stringifyPrimitive"],
  "main/errors.mjs": ["node", "flattenError", "formatError", "treeifyError", "toDotPath", "prettifyError"],
  "main/iso_time.mjs": ["timeSource", "time"],
};
const entry = path.join(out, path.basename(input));
const entrySource = readFileSync(entry, "utf8");
for (const [relativePath, names] of Object.entries(movedGroups)) {
  const source = readFileSync(path.join(out, relativePath), "utf8");
  for (const name of names) {
    assert.match(source, new RegExp(`^function ${name}\\(`, "m"), `${name} is absent from ${relativePath}`);
    assert.doesNotMatch(entrySource, new RegExp(`^function ${name}\\(`, "m"), `${name} remained in the entry`);
  }
}
const candidate = await entryGraph(entry);
assert.deepEqual(
  [...candidate.modules.keys()].sort(),
  ["main/errors.mjs", "main/format.mjs", "main/iso_time.mjs", path.basename(input)].sort()
);

function observe(api) {
  const schema = api.z.object({
    name: api.z.string().min(2),
    occurredAt: api.z.iso.datetime({ offset: true, precision: 0 }),
    startedAt: api.z.iso.time({ precision: 0 }),
  });
  const good = {
    name: "Ada",
    occurredAt: "2030-02-28T21:30:00+02:00",
    startedAt: "21:30:00",
  };
  const bad = { name: "A", occurredAt: "2030-02-30T21:30:00+02:00", startedAt: "21:30" };
  const parsed = schema.parse(good);
  const safe = schema.safeParse(bad);
  assert.equal(safe.success, false);
  const issueSummary = (error) =>
    error.issues.map(({ code, path: issuePath, message }) => ({
      code,
      path: [...issuePath],
      message,
    }));
  let thrown;
  try {
    schema.parse(bad);
  } catch (error) {
    thrown = { name: error.name, message: error.message, issues: issueSummary(error) };
  }
  assert.ok(thrown, "parse of invalid data must throw");
  const error = safe.error;
  return {
    parsed,
    safe: { success: safe.success, issues: issueSummary(error) },
    thrown,
    formatted: {
      flatten: api.z.flattenError(error),
      format: api.z.formatError(error),
      tree: api.z.treeifyError(error),
      pretty: api.z.prettifyError(error),
      methodFlatten: error.flatten(),
      methodFormat: error.format(),
    },
  };
}

const original = await entryGraph(input);
const plain = (value) => structuredClone(value);
const expected = plain(observe(original.api));
const actual = plain(observe(candidate.api));
assert.deepEqual(actual, expected);
assert.deepEqual(expected.parsed, {
  name: "Ada",
  occurredAt: "2030-02-28T21:30:00+02:00",
  startedAt: "21:30:00",
});
assert.equal(expected.safe.success, false);
assert.deepEqual(
  expected.safe.issues.map(({ path: issuePath }) => issuePath),
  [["name"], ["occurredAt"], ["startedAt"]]
);
assert.equal(expected.thrown.issues.length, 3);
process.stdout.write(
  "Zod layout: 3 extracted groups (2 + 6 + 2 declarations), 4 loaded modules; public parse and validation errors match.\n"
);
