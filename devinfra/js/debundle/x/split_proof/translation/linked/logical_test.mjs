import assert from "node:assert/strict";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { split, writeCertificate } from "../testing/split.mjs";
import { observe, prepare, root } from "./harness.mjs";

// A selected right operand reads a later lexical binding in the source. Moving
// that binding before the read must not turn the TDZ failure into success.
for (const [operator, evaluateRight] of [
  ["&&", true],
  ["||", false],
  ["??", null],
]) {
  const dir = path.join(root, `tdz-${operator}`);
  const files = prepare(dir, {
    source: `export const result = ${JSON.stringify(evaluateRight)} ${operator} late; const late = "ready";`,
    provider: "",
    spec: {
      entry: "entry.mjs",
      modules: { "late.mjs": ["#1"], "entry.mjs": ["#0"] },
      order: ["late.mjs"],
      sequential: true,
    },
  });
  assert.deepEqual(observe(files.sourceFile, "result"), { error: "ReferenceError" });
  const out = path.join(dir, "out");
  const plan = {
    entry: "entry.mjs",
    modules: [
      { name: "entry.mjs", stmts: [0], imports: [["late.mjs", ["late"]]], exports: [] },
      { name: "late.mjs", stmts: [1], imports: [], exports: [["late", "late"]] },
    ],
  };
  const certificate = writeCertificate(plan, path.join(dir, "certificate.json"));
  const request = { source: files.sourceFile, spec: files.specFile, out, certificate, require: "all-outcomes" };
  const refused = split(request);
  assert.equal(refused.status, "refused", refused.log);
  assert(!existsSync(out));
  mkdirSync(out);
  const sentinel = path.join(out, "sentinel.txt");
  writeFileSync(sentinel, "keep these bytes\n");
  const existing = split({ ...request, allowExistingOut: true });
  assert.equal(existing.status, "refused", existing.log);
  assert.equal(readFileSync(sentinel, "utf8"), "keep these bytes\n");
}
