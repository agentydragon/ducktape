import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { test } from "node:test";
import { parse } from "yaml";

// Debundle decodes booleans and numbers after parsing, in the spec reader.
const reference = (source) => parse(source, { schema: "failsafe", uniqueKeys: true });

function probe(input) {
  const run = spawnSync(process.env.YAML_PROBE, { input, encoding: "utf8" });
  assert.ifError(run.error);
  return run;
}

for (const [name, source] of [
  ["plain path and trailing comment", "base_url: /team's/app/ # docs/"],
  ["fragment and mapping colon", "url: https://example.org/app/#home # ignored"],
  ["string scalars", "values: [001, true, false, 1e6, null, ~, '']"],
  ["quoted punctuation", `'team''s: key': "a \\"quote\\" # data" # ignored`],
  ["nested flow", "items: [{match: 'a, # b', names: [one, two]}, {}]"],
  ["multiline flow", "values: [one, # ignore ]\n  {nested: ['two\n    # data', three]}]"],
  ["literal block", "match: |-\n  const x = 1;\n  # data\n"],
  ["folded block", "note: >\n  first line\n  second line\n"],
  ["block sequence", "items:\n  - match: key:value\n    name: 'a # b'\n  - match: π"],
]) {
  test(name, () => {
    const run = probe(source);
    assert.equal(run.status, 0, run.stderr);
    assert.deepEqual(JSON.parse(run.stdout), reference(source));
  });
}

for (const source of ["key: one\n'key': two", "items: [{key: one, key: two}]", "items:\n  - key: one\n    key: two"]) {
  test(`duplicate key: ${source}`, () => {
    assert.throws(() => reference(source), { code: "DUPLICATE_KEY" });
    const run = probe(source);
    assert.equal(run.status, 1);
    assert.match(run.stderr, /duplicate YAML key/);
  });
}
