import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { reporterParser } from "./reporter_parser.mjs";

const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "stack-contract-"));
const source = path.join(root, "source");
const out = path.join(root, "out");
const entry = "entry.mjs";
const input = path.join(source, entry);
const ops = path.join(root, "moves.json");
mkdirSync(source);
writeFileSync(input, readFileSync(path.join(import.meta.dirname, "fixtures/stack_presentation", entry)));
writeFileSync(
  ops,
  JSON.stringify([
    { op: "rename", module: entry, binding: "sample", to: "capture" },
    { source: entry, target: "capture.mjs", units: [0, 2] },
  ])
);
const verdict = JSON.parse(
  execFileSync(process.env.OPERATIONS, ["--frame-map", input, ops, out], { encoding: "utf8" })
);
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
function observe(stacks, registrationParser, sampleParser = registrationParser) {
  const registry = new Map(writes.map(([site, id]) => [stacks[site], id]));
  const byFile = new Map();
  for (const [stack, id] of registry) byFile.set(registrationParser(stack)[0].filename, id);
  const attachment = byFile.get(sampleParser(stacks.sample)[0].filename);
  return { ids: [...registry.values()], attachment, branch: attachment === "second" };
}

Error.stackTraceLimit = 1;
const before = await capture(source);
const after = await capture(out);
const original = observe(before, parse);
assert.deepEqual(original, { ids: ["updated", "second"], attachment: "second", branch: true });

const [frame] = parse(after.sample);
assert.equal(frame.function, "capture");
assert.equal(frame.filename, pathToFileURL(path.join(out, "capture.mjs")).href);
assert.notEqual(after.first, before.first);
const originalLine = parse(before.sample)[0].lineno;
const lineBranch = (stack) => parse(stack)[0].lineno === originalLine;
assert.equal(lineBranch(before.sample), true);
assert.equal(lineBranch(after.sample), false);
assert.deepEqual(observe(after, parse), { ids: original.ids, attachment: "updated", branch: false });
assert.deepEqual(observe(after, mapped, parse), { ids: original.ids, attachment: undefined, branch: false });
assert.deepEqual(observe(after, mapped), original);
