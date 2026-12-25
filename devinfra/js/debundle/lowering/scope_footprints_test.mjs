import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { acorn, dump, eslintScope } from "../frontend/parser.mjs";
import { parseModule, topLevelStatements } from "../frontend/scope_metadata.mjs";
import { compareReads, scopeFootprints } from "./scope_footprints.mjs";

const source = `
class Sample {
  static field = now;
  static { inBlock; }
  [shared] = shared;
  later = onInstance;
  static callback = () => onCall;
  nested = class { static value = afterConstruction; };
}
`;
const parsed = parseModule(source, acorn.parse, eslintScope);
const [expected] = scopeFootprints(parsed.scopes, topLevelStatements(parsed.ast));
const input = path.join(process.env.TEST_TMPDIR, "sample.json");
writeFileSync(input, JSON.stringify(dump(source)));
const actual = JSON.parse(execFileSync(process.env.LOWER, [input], { encoding: "utf8" }));

const eager = new Set(["now", "inBlock", "shared"]);
assert.deepEqual(expected.eager, eager);
assert.deepEqual(new Set(actual.rawEager), eager);
assert.deepEqual(new Set(actual.rawLazy), new Set(["shared", "onInstance", "onCall", "afterConstruction"]));
assert.deepEqual(compareReads(expected, actual), { miss: [], missE: [], extra: [] });

// The union of reads stays exact, so only the eager check can catch this mutation.
for (const name of eager) {
  const moved = {
    rawEager: actual.rawEager.filter((x) => x !== name),
    rawLazy: [...new Set([...actual.rawLazy, name])],
  };
  assert.deepEqual(compareReads(expected, moved), { miss: [], missE: [name], extra: [] });
}
