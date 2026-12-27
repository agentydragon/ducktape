import assert from "node:assert/strict";
import { cpSync, existsSync, mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { certifyStartup, debundle } from "../../check_move.mjs";
import { moduleImport, writePublicationSpec } from "./spec_helper.mjs";

const fixtures = path.join(import.meta.dirname, "../../fixtures");
const tmp = process.env.TEST_TMPDIR;

async function runSplit(input, spec) {
  const source = path.join(input, "entry.mjs");
  const out = path.join(tmp, `${path.basename(input)}-out`);
  const verdict = certifyStartup([...spec.args(out)]);

  const imports = Object.fromEntries(
    verdict.modules.map((file) => {
      const ast = parseModule(path.join(out, file));
      return [file, ast.body.filter((s) => s.type === "ImportDeclaration").map((s) => s.source.value)];
    })
  );
  const original = await import(pathToFileURL(source));
  const entry = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.deepEqual({ ...entry }, { ...original });
  return { out, imports, entry };
}

test("a selector moves a helper into a module and preserves its exported result", async () => {
  const fixture = path.join(fixtures, "simple_move");
  const input = mkdtempSync(path.join(tmp, "simple-move-"));
  cpSync(fixture, input, { recursive: true, dereference: true });
  const spec = writePublicationSpec(input, {
    chunks: [
      { id: "main", file: "entry.mjs", roots: [], importOrder: ["elements"], imports: [moduleImport("elements")] },
    ],
    modules: [{ name: "elements", members: ["helper"], imports: [] }],
  });
  const { out, imports, entry } = await runSplit(input, spec);
  assert.deepEqual(imports, { "entry.mjs": ["./main/elements.mjs"], "main/elements.mjs": [] });
  const elements = await import(pathToFileURL(path.join(out, "main/elements.mjs")));
  assert.deepEqual({ ...elements }, { helper: 7 });
  assert.deepEqual({ ...entry }, { result: 7 });
});

test("selector ownership expresses a two-module dependency chain", async () => {
  const fixture = path.join(fixtures, "two_moves");
  const input = mkdtempSync(path.join(tmp, "two-moves-"));
  cpSync(fixture, input, { recursive: true, dereference: true });
  const spec = writePublicationSpec(input, {
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: [],
        importOrder: ["a", "b"],
        imports: [moduleImport("b")],
      },
    ],
    modules: [
      { name: "a", members: ["a"], imports: [] },
      { name: "b", members: ["b"], imports: [moduleImport("a")] },
    ],
  });
  const { imports, entry } = await runSplit(input, spec);
  assert.deepEqual(imports, { "entry.mjs": ["./main/b.mjs"], "main/b.mjs": ["./a.mjs"], "main/a.mjs": [] });
  assert.deepEqual({ ...entry }, { result: 7 });
});

test("ordered calls stay ordered, and a selector that moves the later call is refused", async () => {
  const fixture = path.join(fixtures, "ordered_calls");
  const input = mkdtempSync(path.join(tmp, "ordered-calls-"));
  cpSync(fixture, input, { recursive: true, dereference: true });
  const safe = writePublicationSpec(input, {
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: [],
        importOrder: ["counter", "call"],
        imports: [moduleImport("counter"), moduleImport("call")],
      },
    ],
    modules: [
      { name: "counter", members: ["count", "next"], imports: [] },
      { name: "call", members: ["invoke"], imports: [moduleImport("counter")] },
    ],
  });
  const { entry, imports } = await runSplit(input, safe);
  assert.deepEqual({ ...entry }, { first: 1, result: 2 });
  assert.deepEqual(imports["main/call.mjs"], ["./counter.mjs"]);

  const unsafe = writePublicationSpec(input, {
    chunks: [
      {
        id: "main",
        file: "entry.mjs",
        roots: [],
        importOrder: ["counter", "later"],
        imports: [moduleImport("counter"), moduleImport("later")],
      },
    ],
    modules: [
      { name: "counter", members: ["count", "next"], imports: [] },
      { name: "later", members: ["result"], imports: [moduleImport("counter")] },
    ],
  });
  const out = path.join(tmp, "second-call-first");
  const refusal = debundle([...unsafe.args(out)], 1);
  assert.equal(refusal.status, "rejected");
  assert.equal(existsSync(out), false);
  assert.match(readFileSync(path.join(input, "entry.mjs"), "utf8"), /const result = invoke\(next\)/);
});
