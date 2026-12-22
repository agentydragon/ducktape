// The Lean ESTree model reads every field the dumper writes: decoding a dump and encoding the tree gives back the
// same JSON, for every dumper option, and `Node.children` walks the nodes in the JSON's field order. A malformed node
// is refused with the path to it.
import { strict as assert } from "node:assert";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { dump } from "../frontend/parser.mjs";

const work = mkdtempSync(join(tmpdir(), "estree-round-trip-"));
const run = (files) => execFileSync(process.env.ROUND_TRIP, files, { encoding: "utf8" }).trim().split("\n");

const sources = ["estree_syntax", "estree_syntax_default", "estree_syntax_function"]
  .map((name) => new URL(`./testdata/${name}.mjs.txt`, import.meta.url))
  .concat([new URL("../frontend/scope_metadata.mjs", import.meta.url)]);
const options = [{}, { includeOpaqueCaptures: true }, { legacy: true }, { includeOpaqueCaptures: true, legacy: true }];
const files = sources.flatMap((url, i) =>
  options.map((option, j) => {
    const file = join(work, `${i}-${j}.json`);
    writeFileSync(file, JSON.stringify(dump(readFileSync(url, "utf8"), option)));
    return file;
  })
);
assert.deepEqual(
  run(files),
  files.map(() => "same")
);

const program = dump(readFileSync(sources[0], "utf8"));
const index = program.body.findIndex(
  (s) => s.type === "ExpressionStatement" && s.expression.type === "AssignmentExpression"
);
delete program.body[index].expression.right.right.expression.callee;
const malformed = join(work, "malformed.json");
writeFileSync(malformed, JSON.stringify(program));
const [refusal] = run([malformed]);
assert.ok(
  refusal.startsWith(`error .body[${index}].expression.right.right.expression: CallExpression: missing field "callee"`),
  refusal
);
