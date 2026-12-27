import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";

function yamlMember(member, index) {
  if (typeof member === "string") member = { name: member };
  const selector = member.selector ?? { binding: { name: member.name, ...(member.kind ? { kind: member.kind } : {}) } };
  const name = member.readableName ?? member.name ?? selector.binding?.name ?? `member_${index}`;
  return [`  - name: ${JSON.stringify(name)}`, `    selector: ${JSON.stringify(selector)}`].join("\n");
}

function yamlSourceMatch(match) {
  const lines = [`  - match: ${JSON.stringify(match.match)}`];
  if (match.bindings) lines.push(`    bindings: ${JSON.stringify(match.bindings)}`);
  if (match.claimStatement) lines.push("    claim_statement: true");
  return lines.join("\n");
}

function yamlImport(name, sourceChunks) {
  return name === "main" || sourceChunks.some((chunk) => chunk.id === name)
    ? `{ chunk: ${name} }`
    : `{ module: ${name} }`;
}

export function writeSelectorSpec(
  entry,
  modules,
  {
    flags = [],
    host,
    chunkImports = modules.map(({ id }) => id),
    importOrder = modules.map(({ id }) => id),
    sourceChunks = [],
    specRoot = path.dirname(entry),
    inputFiles = [path.relative(path.dirname(entry), entry)],
  } = {}
) {
  const inputRoot = path.dirname(entry);
  const root = specRoot;
  const modulesRoot = path.join(root, "modules");
  const config = path.join(root, "config.yaml");
  const entryRelative = path.relative(inputRoot, entry).split(path.sep).join("/");
  const jsList = path.join(root, "js-files.txt");
  writeFileSync(jsList, inputFiles.join("\n") + "\n");

  for (const module of modules) {
    const file = path.join(modulesRoot, "local", `${module.id}.yaml`);
    const members = (module.members ?? []).map(yamlMember);
    const matches = (module.sourceMatches ?? []).map(yamlSourceMatch);
    const imports = (module.imports ?? []).map((name) => (name === "main" ? "{ chunk: main }" : `{ module: ${name} }`));
    const body = [
      ...(members.length ? [`members:\n${members.join("\n")}`] : []),
      ...(matches.length ? [`source_matches:\n${matches.join("\n")}`] : []),
      `imports: [${imports.join(", ")}]`,
    ].join("\n");
    mkdirSync(path.dirname(file), { recursive: true });
    writeFileSync(file, body + "\n");
  }

  writeFileSync(
    config,
    [
      "main_chunk_id: main",
      ...(host ? [`host: ${JSON.stringify(host)}`] : []),
      `inputs: { root: ${JSON.stringify(inputRoot)}, js_list_path: ${JSON.stringify(jsList)} }`,
      "chunks:",
      "  main:",
      "    module_roots: [local]",
      "    unassigned_mode: { kind: inline_in_entry }",
      `    import_order: [${importOrder.join(", ")}]`,
      `    imports: [${chunkImports.map((name) => yamlImport(name, sourceChunks)).join(", ")}]`,
      ...sourceChunks.flatMap(({ id, imports = [] }) => [
        `  ${id}:`,
        `    imports: [${imports.map((name) => yamlImport(name, sourceChunks)).join(", ")}]`,
      ]),
      "",
    ].join("\n")
  );

  const hasSpec = flags.includes("--spec-config");
  return [
    "--lower-all",
    ...flags,
    ...(hasSpec ? [] : ["--spec-config", config, "--modules-root", modulesRoot, "--chunk", `main=${entryRelative}`]),
    ...sourceChunks.flatMap(({ id, file }) => ["--chunk", `${id}=${file}`]),
    entry,
  ];
}

export function stageSelectorSpec(source, modules, options = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "selector-spec-"));
  const entry = path.join(root, options.entry ?? "entry.mjs");
  const out = path.join(root, "out");
  writeFileSync(entry, source);
  const args = writeSelectorSpec(entry, modules, options);
  args.push(out);
  return { entry, out, args };
}

export function stageExistingSelectorSpec(entry, modules, options = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "selector-spec-"));
  const out = path.join(root, "out");
  const args = writeSelectorSpec(entry, modules, { ...options, specRoot: root });
  args.push(out);
  return { entry, out, args };
}
