import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";

// Write the same authored tree spec that a checked-in fixture uses. Callers
// provide selectors by name or as complete selector objects; this helper does
// not infer ownership from source positions or operation logs.
export function writePublicationSpec(root, { main = "main", chunks, modules, host }) {
  const specRoot = path.join(root, "selector-spec");
  const modulesRoot = path.join(specRoot, "modules");
  mkdirSync(modulesRoot, { recursive: true });
  for (const { roots = [] } of chunks) {
    for (const moduleRoot of roots) mkdirSync(path.join(modulesRoot, moduleRoot), { recursive: true });
  }

  const chunkLines = chunks.flatMap(({ id, file, roots = [], importOrder, imports }) =>
    file
      ? [
          `  ${JSON.stringify(id)}:`,
          `    module_roots: ${JSON.stringify(roots)}`,
          `    unassigned_mode: { kind: inline_in_entry }`,
          `    import_order: ${JSON.stringify(importOrder)}`,
          `    imports: ${JSON.stringify(imports)}`,
          `    # ${JSON.stringify(file)} is supplied on the command line below.`,
        ]
      : [`  ${JSON.stringify(id)}:`, "    imports: []"]
  );
  const config = [
    `main_chunk_id: ${JSON.stringify(main)}`,
    "inputs: { root: ., js_list_path: js-files.txt }",
    ...(host ? [`host: ${JSON.stringify(host)}`] : []),
    "chunks:",
    ...chunkLines,
    "",
  ].join("\n");
  const configPath = path.join(specRoot, "config.yaml");
  writeFileSync(configPath, config);

  for (const { root: moduleRoot, name, members = [], sourceMatches = [], imports } of modules) {
    const modulePath = path.join(modulesRoot, ...(moduleRoot ? [moduleRoot] : []), `${name}.yaml`);
    mkdirSync(path.dirname(modulePath), { recursive: true });
    const rows = ["members:"];
    for (const member of members) {
      const selector = typeof member === "string" ? { binding: { name: member } } : member;
      rows.push(`  - selector: ${JSON.stringify(selector)}`);
    }
    if (sourceMatches.length) {
      rows.push("source_matches:");
      for (const { match, bindings, claim_statement } of sourceMatches) {
        rows.push(`  - match: ${JSON.stringify(match)}`);
        if (bindings) rows.push(`    bindings: ${JSON.stringify(bindings)}`);
        if (claim_statement) rows.push("    claim_statement: true");
      }
    }
    if (imports === undefined) throw new Error(`module ${name} needs an explicit imports row`);
    rows.push(`imports: ${JSON.stringify(imports)}`, "");
    writeFileSync(modulePath, rows.join("\n"));
  }

  const entry = chunks.find(({ id }) => id === main);
  if (!entry) throw new Error(`missing main chunk ${main}`);
  return {
    config: configPath,
    modulesRoot,
    args(out) {
      return [
        "--spec-config",
        configPath,
        "--modules-root",
        modulesRoot,
        ...chunks.flatMap(({ id, file, module }) => {
          const target = file ?? module;
          return target ? ["--chunk", `${id}=${target}`] : [];
        }),
        path.join(root, entry.file),
        out,
      ];
    },
  };
}

export const binding = (name) => ({ binding: { name } });
export const exported = (name) => ({ export: name });
export const moduleImport = (module) => ({ module });
export const chunkImport = (chunk) => ({ chunk });
export const qualifiedImport = (chunk, module) => ({ chunk, module });
