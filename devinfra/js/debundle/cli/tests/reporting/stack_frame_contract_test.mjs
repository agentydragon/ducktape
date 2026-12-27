import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { reporterParser } from "../../reporter_parser.mjs";
import { debundle } from "../../check_move.mjs";

const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "stack-contract-"));
const source = path.join(root, "source");
const out = path.join(root, "out");
const entry = "entry.mjs";
const input = path.join(source, entry);
mkdirSync(source);
writeFileSync(input, readFileSync(path.join(import.meta.dirname, "../../fixtures/stack_presentation", entry)));
const modules = path.join(root, "modules");
const moduleRoot = path.join(modules, "library");
mkdirSync(moduleRoot, { recursive: true });
writeFileSync(
  path.join(moduleRoot, "capture.yaml"),
  `imports: []\nmembers:\n  - selector: { binding: { name: first, kind: function_declaration } }\n  - name: capture\n    selector: { binding: { name: sample, kind: function_declaration } }\n`
);
const config = path.join(root, "config.yaml");
writeFileSync(path.join(source, "js-files.txt"), "entry.mjs\n");
writeFileSync(
  config,
  `main_chunk_id: main\ninputs: { root: ${JSON.stringify(source)}, js_list_path: ${JSON.stringify(path.join(source, "js-files.txt"))} }\nchunks:\n  main:\n    module_roots: [library]\n    unassigned_mode: { kind: inline_in_entry }\n    import_order: [capture]\n    imports: [{ module: capture }]\nhost: { builtins: [ecmascript] }\n`
);
const verdict = debundle([
  "--frame-map",
  "--renames=on",
  "--spec-config",
  config,
  "--modules-root",
  modules,
  "--chunk",
  "main=entry.mjs",
  input,
  out,
]);
assert.equal(verdict.status, "accepted");
const artifact = (dir, name) => ({
  url: pathToFileURL(path.join(dir, name)).href,
  sha256: createHash("sha256")
    .update(readFileSync(path.join(dir, name)))
    .digest("hex"),
});

const deployment = { source: (m) => artifact(source, m), output: (m) => artifact(out, m) };
function parse(stack) {
  const [, fn, filename, line, col] = /\n {4}at ([^ ]+) \((file:.*):(\d+):(\d+)\)$/.exec(stack);
  return [{ function: fn, filename, lineno: Number(line), colno: Number(col) }];
}

const mapped = reporterParser(parse, verdict.frameMap, deployment);

// Site IDs come from the public API, never from a function name or coordinate in a frame.
async function capture(dir) {
  const { first, second, sample } = await import(pathToFileURL(path.join(dir, entry)));
  const stacks = { first: first(), second: second(), sample: sample() };
  assert.equal(first(), stacks.first);
  return stacks;
}

const writes = [
  ["first", "initial"],
  ["second", "second"],
  ["first", "updated"],
];
function observe(stacks, presentation, events = writes, sampleFilename = presentation.filename) {
  const { render, filename } = presentation;
  const registry = new Map(events.map(([site, id]) => [render(stacks[site]), id]));
  const byFile = new Map();
  for (const [stack, id] of registry) byFile.set(filename(stack), id);
  const attachment = byFile.get(sampleFilename(render(stacks.sample)));
  return { ids: [...registry.values()], attachment, branch: attachment === "second" };
}

Error.stackTraceLimit = 1;
const before = await capture(source);
const after = await capture(out);

// Check both SamePartition premises over the entire finite Site type. A
// count alone cannot tell which site's write replaced which other site's.
const sites = Object.keys(before);
function partitions({ render, filename }) {
  function same(key) {
    return sites.every((i) =>
      sites.every((j) => (key(before[i]) === key(before[j])) === (key(after[i]) === key(after[j])))
    );
  }
  return { stacks: same(render), files: same((stack) => filename(render(stack))) };
}

const raw = { render: (stack) => stack, filename: (stack) => parse(stack)[0].filename };
const paired = { ...raw, filename: (stack) => mapped(stack)[0].filename };
const original = observe(before, raw);
assert.deepEqual(original, { ids: ["updated", "second"], attachment: "second", branch: true });

const [frame] = parse(after.sample);
assert.equal(frame.function, "capture");
assert.equal(frame.filename, pathToFileURL(path.join(out, "main", "capture.mjs")).href);
assert.notEqual(after.first, before.first);
const originalLine = parse(before.sample)[0].lineno;
const lineBranch = (stack) => parse(stack)[0].lineno === originalLine;
assert.equal(lineBranch(before.sample), true);
assert.equal(lineBranch(after.sample), false);
assert.deepEqual(partitions(raw), { stacks: true, files: false });
assert.deepEqual(observe(after, raw), { ids: original.ids, attachment: "updated", branch: false });
assert.deepEqual(observe(after, paired, writes, raw.filename), {
  ids: original.ids,
  attachment: undefined,
  branch: false,
});

// The same digest-bound parser serves both deployments and both reads.
for (const site of sites) {
  assert.deepEqual(mapped(before[site]), parse(before[site]));
  assert.deepEqual(mapped(after[site]), parse(before[site]));
}
assert.deepEqual(partitions(paired), { stacks: true, files: true });
assert.deepEqual(observe(before, paired), original);
assert.deepEqual(observe(after, paired), original);

// A coarse presentation: filename and six-line block. first and second
// collide; sample has a separate key but registers the same filename.
function coarse(parser) {
  return {
    render(stack) {
      const [{ filename, lineno }] = parser(stack);
      return JSON.stringify([filename, Math.floor((lineno - 1) / 6)]);
    },
    filename: (key) => JSON.parse(key)[0],
  };
}
const events = [...writes, ["sample", "report"]];
const blocks = coarse(mapped);
const expected = { ids: ["updated", "report"], attachment: "report", branch: false };
assert.deepEqual(partitions(blocks), { stacks: true, files: true });
assert.deepEqual(observe(before, blocks, events), expected);
assert.deepEqual(observe(after, blocks, events), expected);

// A bijection of locations is insufficient: exchanging two original sites
// changes the collision partner of first but leaves two keys and one file.
const swapped = structuredClone(verdict.frameMap);
const second = swapped.sites.find((site) => site.to.function === "second");
const sample = swapped.sites.find((site) => site.to.function === "sample");
[second.to, sample.to] = [sample.to, second.to];
const wrong = coarse(reporterParser(parse, swapped, deployment));
assert.deepEqual(partitions(wrong), { stacks: false, files: true });
assert.deepEqual(observe(after, wrong, events), { ids: ["report", "second"], attachment: "second", branch: true });
