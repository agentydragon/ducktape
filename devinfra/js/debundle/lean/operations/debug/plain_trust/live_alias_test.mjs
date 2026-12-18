import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { parse } from "acorn";

const read = (file) => readFileSync(new URL(file, import.meta.url), "utf8");

test("forwarded exports follow distinct writes after a provider split", async () => {
  const verdict = JSON.parse(read("split.json"));
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  // A forwarding export alone would leave the requested implementation behind.
  const { body } = parse(read("split/provider/cell.mjs"), { ecmaVersion: "latest", sourceType: "module" });
  const declarations = body.map((node) => node.declaration ?? node);
  assert.ok(
    declarations.some(
      (node) => node.type === "VariableDeclaration" && node.declarations.some((d) => d.id.name === "left")
    )
  );
  const writer = declarations.find((node) => node.type === "FunctionDeclaration" && node.id?.name === "writeLeft");
  assert.ok(
    writer?.body.body.some(
      ({ expression }) => expression?.type === "AssignmentExpression" && expression.left.name === "left"
    ),
    "the requested module must contain the write to left"
  );

  const original = await import("./input/entry.mjs");
  const emitted = await import("./split/entry.mjs");
  assert.deepEqual(Object.keys(emitted), Object.keys(original));
  for (const api of [original, emitted]) {
    const readCells = () => [api.first, api.second, api.snapshot];
    assert.deepEqual(readCells(), [0, 0, 0]);
    api.setFirst(7);
    assert.deepEqual(readCells(), [7, 0, 0]);
    api.setSecond(9);
    assert.deepEqual(readCells(), [7, 9, 0]);
  }
});
