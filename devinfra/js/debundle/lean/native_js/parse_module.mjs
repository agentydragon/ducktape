import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";

export function parseModule(file, { identifierSpans = false } = {}) {
  const args = identifierSpans ? ["parse", "--identifier-spans", file] : ["parse", file];
  const program = JSON.parse(
    execFileSync(process.env.NATIVE_JS, args, { encoding: "utf8", maxBuffer: 64 * 1024 * 1024 })
  );
  assert.equal(program.sourceText, readFileSync(file, "utf8"));
  return program;
}

// Keep repeated references: a second read of a global can be observable.
export function globalReferences(program) {
  const names = [];
  function visit(node) {
    if (!node || typeof node !== "object") return;
    if (node.type === "Identifier" && node.k === "G") names.push(node.name);
    for (const child of Object.values(node)) visit(child);
  }
  visit(program.body);
  return names;
}
