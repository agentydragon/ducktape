import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, cpSync, existsSync, readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { standardBuiltins } from "../../cli/check_move.mjs";

const original = readFileSync(process.argv[2]);
assert.equal(original.length, 204565);
assert.equal(
  createHash("sha256").update(original).digest("hex"),
  "e2478dfecff35578381298798b067b66c0424057a99c4c6ddddc6f6b2fb45eee"
);
const entry = path.join(process.env.TEST_TMPDIR, "entry.mjs");
copyFileSync(process.argv[2], entry);

function split(request, out, expectedExit) {
  const run = spawnSync(process.env.DEBUNDLE, [...standardBuiltins, entry, request, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stderr || run.stdout);
  return JSON.parse(run.stdout);
}

// Leaving the setup code in entry would run Position.prototype.offset ahead of it.
const rejected = path.join(process.env.TEST_TMPDIR, "rejected");
const negative = split(process.argv[4], rejected, 1);
assert.equal(negative.status, "rejected");
// The first opaque setup statement can change as the checker learns more
// builtins. The location block must still cross setup with different memory.
const failure = negative.refusal.scheduleFailure;
assert.equal(failure.why, "memory", negative.reason);
assert.equal(failure.binding, "SourceLocation", negative.reason);
assert.deepEqual(failure.onlyCandidate, [35, 36, 37], negative.reason);
assert.deepEqual(failure.onlyOriginal, [], negative.reason);
assert.equal(failure.original.unit, failure.candidate.unit, negative.reason);
assert.ok(failure.candidate.unit < 35, negative.reason);
assert.equal(existsSync(rejected), false);

const out = path.join(process.env.TEST_TMPDIR, "out");
const verdict = split(process.argv[3], out, 0);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, "certified_startup");
assert.equal(verdict.guarantee, "all_outcomes");
assert.equal(verdict.reference.end, "normal");
assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
assert.deepEqual(readdirSync(out).sort(), ["entry.mjs", "location.mjs", "setup.mjs", "whitespace.mjs"]);
const artifacts = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
if (artifacts) cpSync(out, path.join(artifacts, "strict-tree"), { recursive: true });

const before = await import(pathToFileURL(entry));
const after = await import(pathToFileURL(path.join(out, "entry.mjs")));
assert.deepEqual(Object.keys(after), Object.keys(before));
assert.equal(Object.keys(before).length, 22);
assert.equal("nextLineBreak" in after, false);
const location = await import(pathToFileURL(path.join(out, "location.mjs")));
const whitespace = await import(pathToFileURL(path.join(out, "whitespace.mjs")));
assert.deepEqual(Object.keys(location), ["Position", "SourceLocation", "getLineInfo"]);
assert.deepEqual(Object.keys(whitespace), ["isNewLine", "nextLineBreak"]);
for (const name of Object.keys(location)) assert.equal(after[name], location[name]);
assert.equal(after.isNewLine, whitespace.isNewLine);

function observe(api) {
  for (const name of Object.keys(location)) assert.equal(api.Parser.acorn[name], api[name]);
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
assert.equal(observe(after), observe(before));
