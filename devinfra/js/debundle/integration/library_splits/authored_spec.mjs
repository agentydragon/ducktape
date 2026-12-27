import { copyFileSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { parse } from "acorn";

const HOST_SECTION = Symbol.for("debundle.integration.hostSection");

export function hostFlags(section) {
  return [{ [HOST_SECTION]: section }];
}

export function readHostFlags(flags) {
  return {
    host: flags.find((flag) => typeof flag === "object" && flag !== null && HOST_SECTION in flag)?.[HOST_SECTION],
    args: flags.filter((flag) => typeof flag === "string"),
  };
}

export function memberModule(...names) {
  return [
    "imports: []",
    "members:",
    ...names.map((name) => `  - selector: { binding: { name: ${JSON.stringify(name)} } }`),
  ].join("\n");
}

export function exportModule(...names) {
  return ["imports: []", "members:", ...names.map((name) => `  - selector: { export: ${JSON.stringify(name)} }`)].join(
    "\n"
  );
}

export function selectorsModule({ bindings = [], matches = [] } = {}) {
  return [
    "imports: []",
    ...(bindings.length === 0
      ? []
      : ["members:", ...bindings.map((name) => `  - selector: { binding: { name: ${JSON.stringify(name)} } }`)]),
    ...(matches.length === 0
      ? []
      : [
          "source_matches:",
          ...matches.flatMap((match) => [`  - match: ${JSON.stringify(match)}`, "    claim_statement: true"]),
        ]),
  ].join("\n");
}

export function sourceMatchModule(...matches) {
  return [
    "imports: []",
    "source_matches:",
    ...matches.flatMap((match) => [`  - match: ${JSON.stringify(match)}`, "    claim_statement: true"]),
  ].join("\n");
}

function declaredNames(pattern, names) {
  if (!pattern) return;
  if (pattern.type === "Identifier") {
    names.push(pattern.name);
  } else if (pattern.type === "RestElement") {
    declaredNames(pattern.argument, names);
  } else if (pattern.type === "AssignmentPattern") {
    declaredNames(pattern.left, names);
  } else if (pattern.type === "ArrayPattern") {
    for (const element of pattern.elements) declaredNames(element, names);
  } else if (pattern.type === "ObjectPattern") {
    for (const property of pattern.properties) {
      declaredNames(property.type === "RestElement" ? property.argument : property.value, names);
    }
  }
}

export function firstStatementModule(source) {
  const statement = parse(source, { ecmaVersion: "latest", sourceType: "module" }).body[0];
  if (!statement) throw new Error("authored entry has no top-level statement");
  const declaration = statement.type === "ExportNamedDeclaration" ? statement.declaration : statement;
  const names = [];
  if (declaration?.type === "VariableDeclaration") {
    for (const item of declaration.declarations) declaredNames(item.id, names);
  } else if (declaration?.type === "FunctionDeclaration" || declaration?.type === "ClassDeclaration") {
    declaredNames(declaration.id, names);
  }
  if (names.length > 0) return memberModule(...names);
  return sourceMatchModule(source.slice(statement.start, statement.end));
}

export function writeAuthoredSpec(directory, entry, { owner = "moved", module, host, modules, importOrder }) {
  const authoredModules = modules ?? { [owner]: module };
  const authoredOrder = importOrder ?? Object.keys(authoredModules);
  const stagedEntry = path.join(directory, path.basename(entry));
  if (path.resolve(entry) !== path.resolve(stagedEntry)) copyFileSync(entry, stagedEntry);
  writeFileSync(path.join(directory, "js-files.txt"), `${path.basename(stagedEntry)}\n`);
  const specDirectory = path.join(directory, "spec");
  const modulesRoot = path.join(specDirectory, "modules");
  const chunkModules = path.join(modulesRoot, "main");
  mkdirSync(chunkModules, { recursive: true });

  const config = path.join(specDirectory, "config.yaml");
  writeFileSync(
    config,
    [
      "main_chunk_id: main",
      'inputs: { root: ".", js_list_path: "js-files.txt" }',
      ...(host === undefined ? [] : [`host: ${JSON.stringify(host)}`]),
      "chunks:",
      "  main:",
      `    file: ${JSON.stringify(path.basename(entry))}`,
      "    module_roots: [main]",
      "    unassigned_mode: { kind: inline_in_entry }",
      `    import_order: [${authoredOrder.join(", ")}]`,
      "    imports:",
      ...authoredOrder.map((id) => `      - module: ${JSON.stringify(id)}`),
      "",
    ].join("\n")
  );
  for (const [id, source] of Object.entries(authoredModules)) {
    const modulePath = path.join(chunkModules, `${id}.yaml`);
    mkdirSync(path.dirname(modulePath), { recursive: true });
    writeFileSync(modulePath, `${source}\n`);
  }
  return { config, modulesRoot, entry: stagedEntry };
}

export function authoredArgs(spec, entry, out, flags = []) {
  return [...flags, "--spec-config", spec.config, "--modules-root", spec.modulesRoot, entry, out];
}
