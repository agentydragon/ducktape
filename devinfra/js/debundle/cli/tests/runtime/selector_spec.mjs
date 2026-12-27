import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";

// Build a real authored YAML layout for small source strings assembled by a
// runtime test. Selectors are explicit names or source-match templates; this
// helper never interprets source positions or legacy operation records.
export function stageSpec(
  source,
  selectors,
  { owner = "moved", ownerImports = [], ownerImportsByName = {}, owners, host, chunks = {}, chunkImports } = {}
) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "runtime-spec-"));
  const entry = path.join(root, "entry.mjs");
  const config = path.join(root, "config.yaml");
  const modulesRoot = path.join(root, "modules");
  const out = path.join(root, "out");
  mkdirSync(modulesRoot);
  const sourceFiles = typeof source === "string" ? { "entry.mjs": source } : source;
  for (const [file, text] of Object.entries(sourceFiles)) {
    const destination = path.join(root, file);
    mkdirSync(path.dirname(destination), { recursive: true });
    writeFileSync(destination, text);
  }
  const ownership = owners ?? { [owner]: selectors };
  const ownerNames = Object.keys(ownership);
  const renames = Object.values(ownership).some((ownerSelectors) =>
    ownerSelectors.some((selector) => selector.outputName)
  );
  const mainImports = chunkImports ?? ownerNames.map((name) => ({ module: name }));
  for (const [name, ownerSelectors] of Object.entries(ownership)) {
    const module = path.join(modulesRoot, `${name}.yaml`);
    const imports = ownerImportsByName[name] ?? (name === owner ? ownerImports : []);
    const importsYaml = imports.length
      ? `imports: [${imports.map((item) => JSON.stringify(item)).join(", ")}]`
      : "imports: []";
    const members = ownerSelectors.filter((selector) => selector.binding || selector.export);
    const sourceMatches = ownerSelectors.filter((selector) => selector.match !== undefined);
    const memberYaml = members.length
      ? `\nmembers:\n${members
          .map(({ outputName, ...selector }) => {
            const memberSelector = `selector: ${JSON.stringify(selector)}`;
            return outputName
              ? `  - name: ${JSON.stringify(outputName)}\n    ${memberSelector}`
              : `  - ${memberSelector}`;
          })
          .join("\n")}`
      : "";
    const sourceMatchYaml = sourceMatches.length
      ? `\nsource_matches:\n${sourceMatches
          .map((selector) => {
            const bindings = selector.bindings?.length ? `\n    bindings: ${JSON.stringify(selector.bindings)}` : "";
            const claim = selector.claimStatement ? "\n    claim_statement: true" : "";
            return `  - match: ${JSON.stringify(selector.match)}${bindings}${claim}`;
          })
          .join("\n")}`
      : "";
    writeFileSync(module, `${importsYaml}${memberYaml}${sourceMatchYaml}\n`);
  }
  writeFileSync(
    config,
    [
      "main_chunk_id: main",
      "inputs: { root: ., js_list_path: js-files.txt }",
      ...(host ? [`host: ${JSON.stringify(host)}`] : []),
      "chunks:",
      "  main:",
      "    unassigned_mode: { kind: inline_in_entry }",
      `    import_order: [${ownerNames.map((name) => JSON.stringify(name)).join(", ")}]`,
      `    imports: [${mainImports
        .map((item) =>
          item.chunk ? `{ chunk: ${JSON.stringify(item.chunk)} }` : `{ module: ${JSON.stringify(item.module)} }`
        )
        .join(", ")}]`,
      ...Object.keys(chunks).flatMap((name) => [
        `  ${name}:`,
        "    unassigned_mode: { kind: inline_in_entry }",
        "    import_order: []",
        "    imports: []",
      ]),
      "",
    ].join("\n")
  );
  return { entry, config, modulesRoot, out, owner, owners: ownerNames, chunks, renames };
}

export function binding(name, kind) {
  return { binding: { name, ...(kind ? { kind } : {}) } };
}

export function renamedBinding(name, outputName, kind) {
  return { ...binding(name, kind), outputName };
}

export function sourceMatch(match, bindings = []) {
  return { match, ...(bindings.length ? { bindings } : {}), ...(bindings.length ? {} : { claimStatement: true }) };
}

export function specArgs(spec, flags = [], out = spec.out) {
  return [
    ...(spec.renames ? ["--renames=on"] : []),
    ...flags,
    "--spec-config",
    spec.config,
    "--modules-root",
    spec.modulesRoot,
    "--chunk",
    "main=entry.mjs",
    ...Object.entries(spec.chunks ?? {}).flatMap(([name, file]) => ["--chunk", `${name}=${file}`]),
    spec.entry,
    out,
  ];
}
