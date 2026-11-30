import assert from "node:assert/strict";
import { dump, astring } from "../../translation/parser.mjs";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { pathToFileURL } from "node:url";

function declaredNames(node) {
  if (node.type === "VariableDeclaration") return node.declarations.map(({ id }) => id.name);
  if (node.type === "FunctionDeclaration" || node.type === "ClassDeclaration") return [node.id.name];
  return [];
}

function containsIdentifier(node, name) {
  if (node?.type === "Identifier" && node.name === name) return true;
  if (!node || typeof node !== "object") return false;
  return Object.entries(node).some(
    ([key, value]) => key !== "loc" && key !== "range" && containsIdentifier(value, name)
  );
}

function validateRequest(ast, operation) {
  assert.equal(operation.importOrder.length, 0, "the first move has no dependency order entries");
  assert(operation.units.length > 0, "a move must select at least one unit");
  assert.equal(new Set(operation.units).size, operation.units.length, "a move selects a unit more than once");
  assert(operation.units.every((unit) => Number.isInteger(unit) && unit >= 0 && unit < ast.body.length));
  assert.notEqual(operation.source, operation.target, "the operation target must be a new module");
}

/** Apply the first operation shape to a real JavaScript bundle. */
export function applyMove(sourceFile, operation, directory) {
  const sourceText = readFileSync(sourceFile, "utf8");
  const ast = dump(sourceText);
  validateRequest(ast, operation);
  const selected = new Set(operation.units);
  const selectedNodes = ast.body.filter((_, unit) => selected.has(unit));
  const retainedNodes = ast.body.filter((_, unit) => !selected.has(unit));
  const names = selectedNodes.flatMap(declaredNames);
  const imported = names.filter((name) => retainedNodes.some((node) => containsIdentifier(node, name)));
  const importLine = imported.length === 0 ? "" : `import { ${imported.join(", ")} } from "./${operation.target}";\n`;
  const targetExports = names.length === 0 ? "" : `\nexport { ${names.join(", ")} };\n`;
  mkdirSync(directory, { recursive: true });
  writeFileSync(
    path.join(directory, operation.source),
    `${importLine}${retainedNodes.map((node) => astring.generate(node)).join("\n")}`
  );
  writeFileSync(
    path.join(directory, operation.target),
    `${selectedNodes.map((node) => astring.generate(node)).join("\n")}${targetExports}`
  );
  return { imported, names };
}

/** Run the Lean operation checker on the exact annotated source passed to the emitter. */
export function checkMove(binary, sourceFile, operation, directory) {
  mkdirSync(directory, { recursive: true });
  const astFile = path.join(directory, "source.ast.json");
  const operationFile = path.join(directory, "operation.json");
  writeFileSync(astFile, JSON.stringify(dump(readFileSync(sourceFile, "utf8"))));
  writeFileSync(operationFile, JSON.stringify(operation));
  const result = spawnSync(binary, [astFile, operationFile], { encoding: "utf8" });
  assert.equal(result.status, operation.expectRejected ? 1 : 0, result.stderr);
  const verdict = JSON.parse(result.stdout.trim());
  assert.equal(verdict.status, operation.expectRejected ? "rejected" : "accepted");
  return verdict;
}

export function importEntry(directory, entry) {
  return import(pathToFileURL(path.join(directory, entry)).href);
}
