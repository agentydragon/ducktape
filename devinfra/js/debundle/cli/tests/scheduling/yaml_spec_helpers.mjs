import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { runDebundle } from "../../check_move.mjs";

const deployment = path.join(import.meta.dirname, "../../fixtures/deployment.json");

export function outputModule(out, name) {
  return path.join(out, "main", name + ".mjs");
}

function selectorYaml(owner) {
  const lines = ["imports:"];
  for (const imported of owner.imports ?? []) {
    if (typeof imported === "string") lines.push(`  - module: ${imported}`);
    else lines.push(`  - chunk: ${imported.chunk}`);
  }
  if (!(owner.imports ?? []).length) lines[0] = "imports: []";
  if (owner.bindings?.length) {
    lines.push("members:");
    for (const binding of owner.bindings) {
      if (typeof binding === "string") {
        lines.push(`  - selector: {binding: {name: ${binding}}}`);
      } else {
        lines.push(`  - name: ${binding.name}`);
        lines.push(`    selector: {binding: {name: ${binding.local}}}`);
      }
    }
  }
  if (owner.sourceMatches?.length) {
    lines.push("source_matches:");
    for (const sourceMatch of owner.sourceMatches) {
      lines.push(`  - match: ${JSON.stringify(sourceMatch.match)}`);
      if (sourceMatch.bindings?.length) {
        lines.push("    bindings:");
        for (const name of sourceMatch.bindings) lines.push(`      - ${name}`);
      }
      if (sourceMatch.claimStatement) lines.push("    claim_statement: true");
    }
  }
  return lines.join("\n") + "\n";
}

export function runSelectorSpec({
  entry = "entry.mjs",
  source,
  files = {},
  chunks = [],
  owners,
  entryImports = owners.map(({ name }) => name),
  importOrder = owners.map(({ name }) => name),
  entryChunkImports = [],
  host,
  deploymentConfig,
  flags = [],
  mode = "certified_startup",
  expectedExit = 0,
}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "selector-layout-"));
  const modulesRoot = path.join(root, "modules");
  const out = path.join(root, "out");
  for (const [relative, contents] of Object.entries({ ...files, [entry]: source })) {
    const destination = path.join(root, relative);
    mkdirSync(path.dirname(destination), { recursive: true });
    writeFileSync(destination, contents);
  }

  for (const owner of owners) {
    const spec = path.join(modulesRoot, "main", owner.name + ".yaml");
    mkdirSync(path.dirname(spec), { recursive: true });
    writeFileSync(spec, selectorYaml(owner));
  }

  const config = path.join(root, "config.yaml");
  const selectedDeployment = deploymentConfig ? path.join(root, "deployment.json") : deployment;
  if (deploymentConfig) writeFileSync(selectedDeployment, JSON.stringify(deploymentConfig));
  const entryRequests = [
    ...entryImports.map((request) =>
      typeof request === "string" ? `{module: ${request}}` : `{chunk: ${request.chunk}}`
    ),
    ...entryChunkImports.map((name) => `{chunk: ${name}}`),
  ];
  const lines = [
    "main_chunk_id: main",
    "inputs: {root: ., js_list_path: js-files.txt}",
    ...(host ? [`host: ${JSON.stringify(host)}`] : []),
    "chunks:",
    "  main:",
    "    module_roots: [main]",
    "    unassigned_mode: {kind: inline_in_entry}",
    `    import_order: [${importOrder.join(", ")}]`,
    `    imports: [${entryRequests.join(", ")}]`,
  ];
  for (const chunk of chunks) {
    lines.push(
      `  ${chunk.name}:`,
      `    file: ${chunk.file}`,
      "    unassigned_mode: {kind: inline_in_entry}",
      "    import_order: []",
      `    imports: [${(chunk.imports ?? [])
        .map((request) => (typeof request === "string" ? `{chunk: ${request}}` : `{chunk: ${request.chunk}}`))
        .join(", ")}]`
    );
  }
  writeFileSync(config, lines.join("\n") + "\n");

  const args = [
    ...(deploymentConfig || (!host && mode === "certified_startup") ? ["--deployment", selectedDeployment] : []),
    "--lower-all",
    ...(mode === "equivalence_only" ? ["--equivalence-only"] : []),
    ...(mode === "placement_only" ? ["--placement-only"] : []),
    ...(owners.some((owner) => owner.bindings?.some((binding) => typeof binding !== "string")) ? ["--renames=on"] : []),
    ...flags,
    "--spec-config",
    config,
    "--modules-root",
    modulesRoot,
    "--chunk",
    `main=${entry}`,
    path.join(root, entry),
    out,
  ];
  const result = runDebundle(args);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.status, ["accepted", "rejected"][expectedExit]);
  return { entry: path.join(root, entry), out, result, verdict };
}
