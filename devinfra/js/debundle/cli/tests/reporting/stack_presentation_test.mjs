import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { debundle } from "../../check_move.mjs";

const entry = path.resolve(import.meta.dirname, "../../fixtures/stack_presentation/entry.mjs");
const work = mkdtempSync(path.join(process.env.TEST_TMPDIR, "stack-presentation-"));

// Both versions run at the same entry URL in separate Node processes. Only
// the first frame participates in the reader, as specified by this profile.
function observe(dir, originalLine = null) {
  const source = `
    Error.stackTraceLimit = 1;
    const {first, second, sample} = await import(${JSON.stringify(pathToFileURL(path.join(dir, "entry.mjs")).href)});
    const registrations = Object.create(null);
    registrations[first()] = "first";
    registrations[second()] = "second";
    registrations[first()] = "updated";
    const parse = text => {
      const [, url, line, column] = /\\((file:.*):(\\d+):(\\d+)\\)$/.exec(text);
      return {url, line, column};
    };
    const ids = Object.keys(registrations).map(key => registrations[key]);
    const byFile = Object.create(null);
    for (const key of Object.keys(registrations)) byFile[parse(key).url] = registrations[key];
    const sampled = parse(sample());
    const lineBranch = sampled.line === ${JSON.stringify(originalLine)};
    Error.stackTraceLimit = 0;
    const collision = first() === second();
    console.log(JSON.stringify({raw: Object.keys(registrations), ids, sampled, lineBranch, collision, attachment: byFile[sampled.url] ?? null}));
  `;
  return JSON.parse(execFileSync(process.execPath, ["--input-type=module", "-e", source], { encoding: "utf8" }));
}
const original = readFileSync(entry);
const base = path.join(work, "entry.mjs");
writeFileSync(base, original);
const before = observe(work);
assert.deepEqual(before.ids, ["updated", "second"]);
assert.equal(before.attachment, "second");
assert.equal(before.collision, true);
assert.equal(observe(work, before.sampled.line).lineBranch, true);

function split(units) {
  const modules = path.join(work, "modules");
  const moduleRoot = path.join(modules, "library");
  const config = path.join(work, "config.yaml");
  const out = path.join(work, "out-" + units.join("-"));
  const entries = units.map((name) => `  - selector: { binding: { name: ${name}, kind: function_declaration } }`);
  mkdirSync(moduleRoot, { recursive: true });
  writeFileSync(path.join(moduleRoot, "worker.yaml"), `imports: []\nmembers:\n${entries.join("\n")}\n`);
  writeFileSync(path.join(work, "js-files.txt"), "entry.mjs\n");
  writeFileSync(
    config,
    `main_chunk_id: main\ninputs: { root: ${JSON.stringify(work)}, js_list_path: ${JSON.stringify(path.join(work, "js-files.txt"))} }\nchunks:\n  main:\n    module_roots: [library]\n    unassigned_mode: { kind: inline_in_entry }\n    import_order: [worker]\n    imports: [{ module: worker }]\nhost: { builtins: [ecmascript] }\n`
  );
  const verdict = debundle([
    "--spec-config",
    config,
    "--modules-root",
    modules,
    "--chunk",
    "main=entry.mjs",
    base,
    out,
  ]);
  assert.equal(verdict.status, "accepted");
  // Install exactly the published modules at their original deployment root.
  for (const name of verdict.modules) {
    const destination = path.join(work, name);
    mkdirSync(path.dirname(destination), { recursive: true });
    writeFileSync(destination, readFileSync(path.join(out, name)));
  }
  try {
    return observe(work, before.sampled.line);
  } finally {
    unlinkSync(path.join(work, "main", "worker.mjs"));
    rmSync(path.join(work, "main"), { recursive: true, force: true });
    writeFileSync(base, original);
  }
}

// All three sites relocate together. Lookup and overwrite order survive;
// an ordinary branch on the original frame URL would still distinguish them.
const together = split(["first", "second", "sample"]);
assert.notDeepEqual(together.raw, before.raw);
assert.deepEqual(together.ids, before.ids);
assert.equal(together.attachment, before.attachment);
assert.notEqual(together.sampled.url, before.sampled.url);

// Both registrations still have distinct keys and the same enumerated values.
// Moving only the reporting site makes the filename lookup miss.
const apart = split(["sample"]);
assert.deepEqual(apart.ids, before.ids);
assert.equal(apart.attachment, null);
assert.equal(apart.lineBranch, false);
