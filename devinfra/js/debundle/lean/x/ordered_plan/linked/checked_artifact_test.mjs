import assert from "node:assert/strict";
import { cpSync, existsSync, readFileSync, readdirSync, renameSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { checkedArtifact } from "../testing/split.mjs";
import { observe, prepare, root } from "./harness.mjs";

if (process.env.DEBUNDLE_LEAN_ASSERT_NO_LEAN === "1") {
  assert(!(process.env.PATH ?? "").split(path.delimiter).some((dir) => existsSync(path.join(dir, "lean"))));
}

const entry = "entry.mjs";
const worker = "worker.mjs";
const readDefinition = "function read() { /* retain this text */ return seed; }";
const source = `const seed = 42;
${readDefinition}
function other() { return seed; }
export const result = read();
const decoy = other();
`;
const spec = { entry, modules: { [entry]: ["result", "decoy"], [worker]: ["seed", "read", "other"] } };
const files = prepare(root, { source, provider: "", spec });
const out = path.join(root, "out");
const requested = "all-outcomes";
const traces = [];
function check(name, status, options = {}) {
  const run = checkedArtifact({
    source: files.sourceFile,
    spec: files.specFile,
    out,
    require: requested,
    ...options,
  });
  assert.equal(run.verdict.status, status, run.log);
  const phases = run.stderr
    .trim()
    .split("\n")
    .filter((line) => line.startsWith('{"elapsed_ms"') || line.startsWith('{"phase"'))
    .map((line) => JSON.parse(line));
  traces.push({ name, exit: status === "certified" ? 0 : 1, verdict: run.verdict, phases });
  return { run, phases: phases.map(({ phase }) => phase) };
}

const emitted = check("emit", "certified");
assert.equal(emitted.run.verdict.guarantee, requested);
assert.deepEqual(emitted.run.files, [entry, worker]);
assert.deepEqual(emitted.phases, [
  "input_parse",
  "source_lowering",
  "checked_construction",
  "output_ast",
  "output_staging",
  "output_comparison",
  "checked_correspondence",
  "output_publication",
]);

const reread = check("check-output", "certified", { checkOutput: true });
assert.deepEqual(reread.run.verdict, emitted.run.verdict);
assert.deepEqual(
  reread.phases,
  emitted.phases.filter((phase) => !["output_staging", "output_publication"].includes(phase))
);
// The closed authored format still accepts every supported optional field.
const schemaFile = path.join(root, "schema.json");
writeFileSync(schemaFile, JSON.stringify({ ...spec, order: [], sequential: false, privateEntryBody: false }));
assert.deepEqual(
  check("valid-authored-schema", "certified", { spec: schemaFile, checkOutput: true }).run.verdict,
  emitted.run.verdict
);
const entryFile = path.join(out, entry);
const workerFile = path.join(out, worker);
assert.deepEqual(observe(files.sourceFile, "result"), { result: 42 });
assert.deepEqual(observe(entryFile, "result"), { result: 42 });
const { read } = await import(pathToFileURL(workerFile).href);
assert.equal(read.name, "read");
assert.equal(Function.prototype.toString.call(read), readDefinition);

const goodWorker = readFileSync(workerFile, "utf8");
const changedCallable = goodWorker.replace(readDefinition, readDefinition.replace("return seed", "return  seed"));
assert.notEqual(changedCallable, goodWorker);
writeFileSync(workerFile, changedCallable);
const wrongText = check("wrong-callable-text", "rejected", { checkOutput: true });
assert.match(wrongText.run.verdict.reason, /output module worker\.mjs differs from its generated ESTree/);
writeFileSync(workerFile, goodWorker);

const goodEntry = readFileSync(entryFile);
writeFileSync(
  entryFile,
  `import { other as read, other } from "./${worker}";
export const result = read();
const decoy = other();
`
);
assert.deepEqual(observe(entryFile, "result"), { result: 42 });
const wrongCell = check("wrong-cell", "rejected", { checkOutput: true });
assert.match(wrongCell.run.verdict.reason, /output module entry\.mjs differs from its generated ESTree/);
writeFileSync(entryFile, goodEntry);

const wrongName = path.join(out, "wrong.mjs");
renameSync(workerFile, wrongName);
const wrongModule = check("wrong-module", "rejected", { checkOutput: true });
assert.match(wrongModule.run.verdict.reason, /output module set differs.*missing: worker\.mjs.*unexpected: wrong\.mjs/);
renameSync(wrongName, workerFile);

const unsupportedSpec = { entry, modules: { [entry]: ["seed", "result", "decoy"], [worker]: ["read", "other"] } };
const unsupportedFile = path.join(root, "unsupported.json");
writeFileSync(unsupportedFile, JSON.stringify(unsupportedSpec));
const fresh = path.join(root, "refused");
const freshRefusal = check("unsupported-fresh", "rejected", { out: fresh, spec: unsupportedFile });
assert.match(freshRefusal.run.verdict.reason, /requested placement changes the source unit order/);
assert(!existsSync(fresh));
writeFileSync(path.join(out, "keep.txt"), "existing output\n");
const snapshot = () =>
  readdirSync(out)
    .sort()
    .map((file) => [file, readFileSync(path.join(out, file))]);
const before = snapshot();
const existing = check("unsupported-existing", "rejected", { spec: unsupportedFile, allowExistingOut: true });
assert.deepEqual(existing.run.verdict, freshRefusal.run.verdict);
assert.deepEqual(snapshot(), before);
assert.deepEqual(existing.phases, ["input_parse", "source_lowering", "checked_construction"]);

// JSON.parse normally discards duplicate members before the spec decoder can
// inspect them. Exercise the actual file boundary, including escaped spellings
// of the same key and duplicate module names, while preserving prior bytes.
const modules = JSON.stringify(spec.modules);
const badSpecs = [
  ["unknown", JSON.stringify({ ...spec, sequentail: true }), /unexpected authored spec field/],
  ["control-metadata", JSON.stringify({ ...spec, fails: "OrderOk" }), /unexpected authored spec field/],
  ["sequential-string", JSON.stringify({ ...spec, sequential: "true" }), /bool/i],
  ["sequential-null", JSON.stringify({ ...spec, sequential: null }), /bool/i],
  ["private-type", JSON.stringify({ ...spec, privateEntryBody: "false" }), /bool/i],
  ["order-type", JSON.stringify({ ...spec, order: "worker.mjs" }), /array/i],
  ["modules-type", JSON.stringify({ ...spec, modules: [] }), /object/i],
  ["selector-type", JSON.stringify({ entry, modules: { [entry]: [3] } }), /string/i],
  [
    "duplicate-field",
    `{"entry":"${entry}","modules":${modules},"sequential":false,"\\u0073equential":true}`,
    /duplicate (authored spec|placement) key/,
  ],
  [
    "duplicate-module",
    `{"entry":"${entry}","modules":{"entry.mjs":["result","decoy"],"worker.mjs":["seed","read","other"],"\\u0077orker.mjs":[]}}`,
    /duplicate (authored spec|placement) key/,
  ],
];
for (const [name, text, reason] of badSpecs) {
  writeFileSync(schemaFile, text);
  const result = check(name, "rejected", { spec: schemaFile, allowExistingOut: true });
  assert.match(result.run.verdict.reason, reason, name);
  assert.deepEqual(snapshot(), before, name);
  assert.deepEqual(result.phases, [], name);
}
const malformedFresh = path.join(root, "malformed-fresh");
const freshMalformed = check("malformed-fresh", "rejected", { spec: schemaFile, out: malformedFresh });
assert.match(freshMalformed.run.verdict.reason, /duplicate (authored spec|placement) key/);
assert(!existsSync(malformedFresh));

const artifacts = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
assert(artifacts);
writeFileSync(path.join(artifacts, "trace.json"), JSON.stringify(traces, null, 2));
writeFileSync(path.join(artifacts, "source.mjs"), source);
writeFileSync(path.join(artifacts, "spec.json"), JSON.stringify(spec, null, 2));
writeFileSync(path.join(artifacts, "unsupported.json"), JSON.stringify(unsupportedSpec, null, 2));
writeFileSync(
  path.join(artifacts, "certificate.json"),
  JSON.stringify({ format: 1, plan: { entry, modules: [] }, proof: { kind: "ordered-plan" } }, null, 2)
);
writeFileSync(
  path.join(artifacts, "deployment.json"),
  JSON.stringify(
    {
      entry,
      chunks: [{ logical_path: entry, source_file: "source.mjs" }],
      placement: "spec.json",
      certificate: "certificate.json",
    },
    null,
    2
  )
);
cpSync(out, path.join(artifacts, "output"), { recursive: true, filter: (file) => !file.endsWith("keep.txt") });
