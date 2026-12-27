import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, cpSync, existsSync, mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { authoredArgs, firstStatementModule, writeAuthoredSpec } from "./authored_spec.mjs";

const originalBytes = readFileSync(process.argv[2]);
assert.equal(originalBytes.length, 204565);
assert.equal(
  createHash("sha256").update(originalBytes).digest("hex"),
  "e2478dfecff35578381298798b067b66c0424057a99c4c6ddddc6f6b2fb45eee"
);
const entry = path.join(process.env.TEST_TMPDIR, "entry.mjs");
copyFileSync(process.argv[2], entry);
const whitespaceModule = [
  "imports: []",
  "members:",
  "  - selector: { export: isNewLine }",
  "  - selector: { binding: { name: nextLineBreak } }",
].join("\n");
const locationModule = [
  "imports: [{ module: acorn/src/whitespace }]",
  "private_helpers: true",
  "members:",
  "  - selector: { export: getLineInfo }",
  "  - selector: { export: Position }",
  "  - selector: { export: SourceLocation }",
].join("\n");

const locationNames = ["Position", "SourceLocation", "getLineInfo"];
const before = await import(pathToFileURL(entry));
assert.equal(Object.keys(before).length, 22);
const expected = observe(before);

function spec(directory, includeSetup) {
  const modules = {
    ...(includeSetup ? { setup: firstStatementModule(readFileSync(entry, "utf8")) } : {}),
    "acorn/src/whitespace": whitespaceModule,
    "acorn/src/locutil": locationModule,
  };
  return writeAuthoredSpec(directory, entry, {
    modules,
    importOrder: [...(includeSetup ? ["setup"] : []), "acorn/src/whitespace", "acorn/src/locutil"],
    host: { builtins: ["ecmascript"] },
  });
}

async function checkLayout(directory, includeSetup) {
  const out = path.join(process.env.TEST_TMPDIR, directory);
  const authored = spec(mkdtempSync(path.join(process.env.TEST_TMPDIR, `${directory}-spec-`)), includeSetup);
  const run = spawnSync(process.env.DEBUNDLE, authoredArgs(authored, authored.entry, out), { encoding: "utf8" });
  assert.ifError(run.error);
  const verdict = JSON.parse(run.stdout);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.ok(existsSync(path.join(out, "main", "acorn", "src", "locutil.mjs")));
  assert.ok(existsSync(path.join(out, "main", "acorn", "src", "whitespace.mjs")));
  assert.equal(existsSync(path.join(out, "main", "setup.mjs")), includeSetup);
  const artifacts = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
  if (artifacts) cpSync(out, path.join(artifacts, directory), { recursive: true });

  const after = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.deepEqual(Object.keys(after), Object.keys(before));
  assert.equal("nextLineBreak" in after, false);
  const location = await import(pathToFileURL(path.join(out, "main", "acorn", "src", "locutil.mjs")));
  const whitespace = await import(pathToFileURL(path.join(out, "main", "acorn", "src", "whitespace.mjs")));
  assert.deepEqual(Object.keys(location), locationNames);
  assert.deepEqual(Object.keys(whitespace), ["isNewLine", "nextLineBreak"]);
  for (const name of locationNames) assert.equal(after[name], location[name]);
  assert.equal(after.isNewLine, whitespace.isNewLine);
  assert.equal(observe(after), expected);
}

await checkLayout("strict-tree", true);
await checkLayout("without-setup", false);

// Moving only the prototype write reads Position before its initialization.
const early = writeAuthoredSpec(mkdtempSync(path.join(process.env.TEST_TMPDIR, "early-")), entry, {
  host: { builtins: ["ecmascript"] },
  module: `imports: [{chunk: main}]
source_matches:
  - match: "Position.prototype.offset = EXPR;"
    claim_statement: true`,
});
const out = path.join(process.env.TEST_TMPDIR, "early-out");
const refused = spawnSync(process.env.DEBUNDLE, authoredArgs(early, early.entry, out), { encoding: "utf8" });
assert.ifError(refused.error);
assert.equal(refused.status, 1, refused.stdout + refused.stderr);
assert.ok(JSON.parse(refused.stdout).refusal?.scheduleFailure, refused.stdout);
assert.equal(existsSync(out), false);

function observe(api) {
  for (const name of locationNames) assert.equal(api.Parser.acorn[name], api[name]);
  const spot = api.getLineInfo("a\r\nb\u2028😀", 7);
  assert.ok(spot instanceof api.Position);
  const shifted = spot.offset(3);
  assert.ok(shifted instanceof api.Position);
  assert.notEqual(shifted, spot);
  assert.deepEqual([spot.line, spot.column, shifted.line, shifted.column], [3, 2, 3, 5]);

  const code = "// hello\r\n'😀';\u2028let x = 1;";
  const tokens = [];
  const comments = [];
  const options = { ecmaVersion: 2022, locations: true, sourceFile: "demo.js" };
  const ast = api.parse(code, { ...options, onToken: tokens, onComment: comments });
  for (const node of [ast, ...ast.body, ...comments, ...tokens]) {
    assert.ok(node.loc instanceof api.SourceLocation);
    assert.equal(node.loc.source, "demo.js");
    assert.deepEqual(node.loc.start, api.getLineInfo(code, node.start));
    assert.deepEqual(node.loc.end, api.getLineInfo(code, node.end));
  }
  assert.equal(ast.body[0].loc.end.column, 5);
  assert.equal(ast.body[1].loc.start.line, 3);
  assert.equal(comments.length, 1);
  assert.equal(tokens[0].type, api.tokTypes.string);

  const bad = "'😀';\r\nlet = ;";
  let failure;
  assert.throws(
    () => api.parse(bad, options),
    (err) => {
      assert.ok(err instanceof SyntaxError);
      assert.ok(err.loc instanceof api.Position);
      assert.deepEqual(err.loc, api.getLineInfo(bad, err.pos));
      assert.deepEqual([err.loc.line, err.loc.column], [2, 6]);
      failure = [err.message, err.pos, err.raisedAt, err.loc];
      return true;
    }
  );
  return JSON.stringify({ ast, comments, tokens, failure });
}
