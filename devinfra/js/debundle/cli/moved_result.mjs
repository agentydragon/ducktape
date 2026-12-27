import assert from "node:assert/strict";
import { existsSync, mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { debundle } from "./check_move.mjs";

// Exercise the same public entry in Node before and after a certified move.
// A refused graph still has an independently observable native outcome.
export async function checkMovedResult({ provider, entry, from = "provider", observe, failure }) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "moved-result-"));
  const input = path.join(root, "entry.mjs");
  const config = path.join(root, "config.yaml");
  const modules = path.join(root, "modules");
  const out = path.join(root, "out");
  writeFileSync(path.join(root, "provider.mjs"), provider);
  writeFileSync(input, entry);
  for (const chunk of ["main", "provider"]) mkdirSync(path.join(modules, chunk), { recursive: true });
  writeFileSync(
    path.join(modules, from, "result.yaml"),
    `imports: ${from === "main" ? "[{chunk: provider}]" : "[]"}
members:
  - selector: {binding: {name: result}}
`
  );
  writeFileSync(
    config,
    `main_chunk_id: main
inputs: {root: ., js_list_path: js-files.txt}
host: {builtins: [ecmascript]}
chunks:
  main:
    file: entry.mjs
    module_roots: [main]
    import_order: ${from === "main" ? "[result]" : "[]"}
    imports: ${from === "main" ? "[{chunk: provider}, {module: result}]" : "[{chunk: provider}]"}
  provider:
    file: provider.mjs
    module_roots: [provider]
    import_order: ${from === "provider" ? "[result]" : "[]"}
    imports: ${from === "provider" ? "[{module: result}]" : "[]"}
`
  );
  const verdict = debundle(
    ["--lower-all", "--spec-config", config, "--modules-root", modules, input, out],
    failure ? 1 : 0
  );
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes", verdict.reason);
  await observe(pathToFileURL(input));
  if (failure) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(verdict.reference.end, failure.end, JSON.stringify(verdict.reference));
    if (failure.cause) assert.equal(verdict.reference.cause, failure.cause);
    if (failure.reason) assert.equal(verdict.reference.reason, failure.reason);
    assert.equal(existsSync(out), false);
    return;
  }
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.ok(verdict.modules.includes(`${from}/result.mjs`));
  await observe(pathToFileURL(path.join(out, "entry.mjs")));
}
