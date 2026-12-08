import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import * as acorn from "acorn";
import * as eslintScope from "eslint-scope";
import { parseModule, topLevelStatements } from "../../translation/scope_metadata.mjs";

const [sourceArg, callerArg] = process.argv.slice(2);
const [source, caller] = [sourceArg, callerArg].map((file) => path.resolve(file));
const code = readFileSync(source, "utf8");
function sha256(bytes) {
  return createHash("sha256").update(bytes).digest("hex");
}
assert.equal(sha256(code), "d73b0a859813332b6ee084a97b6bbe41a5d8a421c26675dd84169215cfc2bdfe");
assert.equal(sha256(readFileSync(caller)), "8ea2ba769352b26a109f89f0c67770cb552fe6346162ef1f783af70d48fe5e25");
const parse = (text) => parseModule(text, acorn.parse, eslintScope);
const parsed = parse(code);
const free = [...new Set(parsed.scopes.globalScope.through.map(({ identifier }) => identifier.name))];
assert.deepEqual(free, ["NaN"]); // A standard, immutable primitive binding already modeled by CoreJS.
const rows = topLevelStatements(parsed.ast).map(({ node }) => node);
assert.deepEqual(
  rows.map(({ type }) => type),
  ["ExportNamedDeclaration", "ExportNamedDeclaration", "ExpressionStatement", "ExportDefaultDeclaration"]
);
assert.deepEqual(
  rows.slice(0, 2).map(({ declaration }) => declaration.id.name),
  ["point", "Basis"]
);
assert.equal(rows[3].declaration.id, null);
assert.equal(rows[2].expression.left.property.name, "prototype");
const actualImport = parse(readFileSync(caller, "utf8")).ast.body[0];
assert.equal(actualImport.source.value, "./basis.js");
assert.equal(actualImport.specifiers[0].imported.name, "Basis");

// d3-shape publishes src/ as ESM with a legacy package manifest. Run its
// shipped caller and target on disk as modules without editing either file.
function observe(basis, bundle) {
  const script = `
import assert from "node:assert/strict";
import factory, * as api from ${JSON.stringify(pathToFileURL(basis).href)};
import bundle from ${JSON.stringify(pathToFileURL(bundle).href)};
assert.deepEqual(Object.keys(api), ["Basis", "default", "point"]);
const {Basis, point} = api;
const pathCalls = [];
const context = {
  moveTo(x,y) { assert.equal(this, context); pathCalls.push(["move",x,y]); },
  lineTo(x,y) { assert.equal(this, context); pathCalls.push(["line",x,y]); },
  bezierCurveTo(...coords) { assert.equal(this, context); pathCalls.push(["curve",...coords]); },
  closePath() { assert.equal(this, context); pathCalls.push(["close"]); },
};
const instance = bundle.beta(1)(context);
assert(instance instanceof Basis);
assert.equal(instance._context, context);
assert.notEqual(factory(context), instance);
assert.equal(factory(context).point, instance.point);
point({_context: context, _x0: 0, _y0: 0, _x1: 6, _y1: 6}, 12, 12);
const directPoint = pathCalls.pop();
assert.deepEqual(directPoint, ["curve",2,2,4,4,6,6]);
instance.lineStart();
assert.equal(instance._point, 0);
for (const x of [0, 6, 12]) instance.point(x,x);
instance.lineEnd();
assert.deepEqual(pathCalls, [
  ["move",0,0], ["line",1,1], ["curve",2,2,4,4,6,6], ["curve",8,8,10,10,11,11], ["line",12,12]
]);
assert.deepEqual([instance._point, instance._x0, instance._y0, instance._x1, instance._y1], [3, 6, 6, 12, 12]);
const pathBeforeThrow = pathCalls.length;
const failure = new Error("supplied bezier failure");
context.bezierCurveTo = function (...coords) {
  assert.equal(this,context);
  pathCalls.push(["curve", ...coords]);
  throw failure;
};
const failed = bundle.beta(1)(context);
failed.lineStart();
failed.point(0,0);
failed.point(6,6);
assert.throws(() => failed.point(12,12), (value) => value === failure);
assert.deepEqual([failed._point, failed._x0, failed._x1], [3, 0, 6]);
assert.deepEqual([failed._y0, failed._y1], [0, 6]);
assert.deepEqual(pathCalls.slice(pathBeforeThrow), [
  ["move",0,0], ["line",1,1], ["curve",2,2,4,4,6,6]
]);
console.log(JSON.stringify({
  directPoint, pathCalls:pathCalls.slice(0,pathBeforeThrow), beforeThrow:pathCalls.slice(pathBeforeThrow),
  earlyThrow:true, partial:[failed._point, failed._x0, failed._x1]
}));
`;
  return JSON.parse(
    execFileSync(process.execPath, ["--experimental-default-type=module", "--input-type=module", "-e", script], {
      encoding: "utf8",
    })
  );
}

console.log(JSON.stringify(observe(source, caller)));
