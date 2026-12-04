import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { dump } from "../../../translation/parser.mjs";
import { split, writeCertificate } from "../testing/split.mjs";
import { sparseNonterminalFixture } from "./module_graph_fixture.mjs";

function probe(kind, input) {
  const request = [{ kind, input }];
  const result = spawnSync(process.env.LINKED_INPUT_CHECKER, [], {
    encoding: "utf8",
    input: JSON.stringify(request) + "\n",
    maxBuffer: 64 * 1024 * 1024,
    timeout: 90_000,
  });
  if (result.error) throw result.error;
  assert.equal(result.status, 0, result.stderr);
  return JSON.parse(result.stdout)[0];
}

// Reuse the sparse_checked_artifact_test.mjs sample: the export is not terminal.
// #2 is the actual result declaration; #1 does not execute or allocate a region.
const { source: sparseSource, spec: sparseSpec } = sparseNonterminalFixture();
const shape = probe("singletonSourceShape", { source: dump(sparseSource), entry: sparseSpec.entry });
assert.deepEqual(shape.output, {
  entry: "entry.mjs",
  modules: [
    {
      name: "entry.mjs",
      body: [
        [0, ["seed"]],
        [2, ["result"]],
      ],
      exports: [["exposed", "seed"]],
    },
  ],
});

// The indexed decoder retains nonterminal export metadata for model tests.
// The explicit-plan production fragment requires inline declarations.
const root = process.env.TEST_TMPDIR;
const source = path.join(root, "sparse-source.mjs");
const spec = path.join(root, "sparse-spec.json");
const out = path.join(root, "sparse-out");
writeFileSync(source, sparseSource);
writeFileSync(spec, JSON.stringify(sparseSpec));
const plan = {
  entry: "entry.mjs",
  modules: [
    { name: "entry.mjs", stmts: [1, 2], imports: [["worker.mjs", ["seed"]]], exports: [] },
    { name: "worker.mjs", stmts: [0], imports: [], exports: [["seed", "seed"]] },
  ],
};
const certificate = writeCertificate(plan, path.join(root, "certificate.json"));
const request = { source, spec, out, certificate, require: "all-outcomes" };
const rejected = split(request);
assert.equal(rejected.status, "refused", rejected.log);
mkdirSync(out);
const worker = path.join(out, "worker.mjs");
const entry = path.join(out, "entry.mjs");
const entryText = 'import { seed } from "./worker.mjs"; export { seed as exposed }; const result = seed;';
writeFileSync(worker, "export const seed = 42;");
writeFileSync(entry, entryText);
const reread = split({ ...request, checkOutput: true });
assert.equal(reread.status, "refused", reread.log);
assert.equal(reread.reason, rejected.reason);
assert.equal(readFileSync(entry, "utf8"), entryText);
