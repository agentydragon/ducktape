import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { copyFileSync, cpSync, readFileSync, readdirSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { certifyMove, movedReadingEntry, refuseSchedule, standardBuiltins } from "../../cli/check_move.mjs";

const original = readFileSync(process.argv[2]);
assert.equal(original.length, 204565);
assert.equal(
  createHash("sha256").update(original).digest("hex"),
  "e2478dfecff35578381298798b067b66c0424057a99c4c6ddddc6f6b2fb45eee"
);
const entry = path.join(process.env.TEST_TMPDIR, "entry.mjs");
copyFileSync(process.argv[2], entry);

const locationNames = ["Position", "SourceLocation", "getLineInfo"];
const before = await import(pathToFileURL(entry));
assert.equal(Object.keys(before).length, 22);
const expected = observe(before);

// The location block can run before setup if it keeps the Position
// constructor and the write to Position.prototype.offset together.
async function checkLayout(request, directory, files) {
  const out = path.join(process.env.TEST_TMPDIR, directory);
  certifyMove(entry, request, out, standardBuiltins);
  assert.deepEqual(readdirSync(out).sort(), files);
  const artifacts = process.env.TEST_UNDECLARED_OUTPUTS_DIR;
  if (artifacts) cpSync(out, path.join(artifacts, directory), { recursive: true });

  const after = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.deepEqual(Object.keys(after), Object.keys(before));
  assert.equal("nextLineBreak" in after, false);
  const location = await import(pathToFileURL(path.join(out, "location.mjs")));
  const whitespace = await import(pathToFileURL(path.join(out, "whitespace.mjs")));
  assert.deepEqual(Object.keys(location), locationNames);
  assert.deepEqual(Object.keys(whitespace), ["isNewLine", "nextLineBreak"]);
  for (const name of locationNames) assert.equal(after[name], location[name]);
  assert.equal(after.isNewLine, whitespace.isNewLine);
  assert.equal(observe(after), expected);
}

await checkLayout(process.argv[3], "strict-tree", ["entry.mjs", "location.mjs", "setup.mjs", "whitespace.mjs"]);
await checkLayout(process.argv[4], "without-setup", ["entry.mjs", "location.mjs", "whitespace.mjs"]);

// Moving only the prototype write reads Position before its initialization.
refuseSchedule(original, [36], movedReadingEntry, standardBuiltins);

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
