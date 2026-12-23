import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import * as acorn from "acorn";
import * as eslintScope from "eslint-scope";
import { parseModule, resolveIdentifiers, topLevelStatements } from "./scope_metadata.mjs";

function unitAt(units, position) {
  const index = units.findIndex(({ start, end }) => start <= position && position < end);
  return index < 0 ? null : index;
}

function bindingVariable(node, meaning) {
  return meaning.get(node)?.variable ?? null;
}

function exportedName(node) {
  return node.name ?? node.value;
}

function identifiersIn(node) {
  if (Array.isArray(node)) return node.flatMap(identifiersIn);
  if (node === null || typeof node !== "object") return [];
  if (node.type === "Identifier") return [node];
  return Object.values(node).flatMap(identifiersIn);
}

/** Build a source-unit dependency index from the frontend parser and resolver. */
export function buildDeclarationIndex(parsed) {
  const { code, ast } = parsed;
  const meaning = resolveIdentifiers(parsed, () => true);
  const units = topLevelStatements(ast);
  const variables = parsed.scopes.scopes
    .flatMap((scope) => scope.variables)
    .filter((variable) => variable.scope.type !== "global" && variable.defs.length > 0)
    .sort((left, right) => {
      const a = left.identifiers[0]?.start ?? Number.MAX_SAFE_INTEGER;
      const b = right.identifiers[0]?.start ?? Number.MAX_SAFE_INTEGER;
      return a - b;
    });
  const keyOf = new Map(variables.map((variable, index) => [variable, `b${index}`]));
  const rows = units.map(({ start, end }, id) => ({
    id,
    start,
    end,
    byteStart: Buffer.byteLength(code.slice(0, start), "utf8"),
    byteLength: Buffer.byteLength(code.slice(start, end), "utf8"),
    bindings: [],
    reads: [],
    writes: [],
    users: [],
    exports: [],
  }));
  const users = new Map(variables.map((variable) => [keyOf.get(variable), new Set()]));

  for (const variable of variables) {
    const key = keyOf.get(variable);
    for (const identifier of variable.identifiers) {
      const id = unitAt(units, identifier.start);
      if (id === null || !variable.defs.some((definition) => definition.name === identifier)) continue;
      rows[id].bindings.push({ key, name: identifier.name });
    }
  }

  for (const scope of parsed.scopes.scopes) {
    for (const reference of scope.references) {
      const variable = meaning.get(reference.identifier)?.variable;
      const key = variable && keyOf.get(variable);
      const id = unitAt(units, reference.identifier.start);
      if (!key || id === null) continue;
      const access = { binding: key, name: reference.identifier.name, start: reference.identifier.start };
      users.get(key).add(id);
      if (reference.isRead()) {
        rows[id].reads.push(access);
      }
      if (reference.isWrite()) rows[id].writes.push({ ...access, readsPrevious: reference.isRead() });
    }
  }

  for (const row of rows) {
    row.users = row.bindings.map(({ key }) => ({ binding: key, units: [...users.get(key)].sort((a, b) => a - b) }));
  }

  const exports = [];
  for (const statement of ast.body) {
    if (statement.type === "ExportNamedDeclaration") {
      if (statement.declaration) {
        const id = unitAt(units, statement.declaration.start);
        if (id !== null)
          for (const identifier of identifiersIn(statement.declaration)) {
            const variable = bindingVariable(identifier, meaning);
            const key = variable && keyOf.get(variable);
            if (key && variable.defs.some((definition) => definition.name === identifier)) {
              const exported = { binding: key, name: identifier.name, exported: identifier.name };
              rows[id].exports.push(exported);
              exports.push(exported);
            }
          }
      }
      for (const specifier of statement.specifiers) {
        if (statement.source) continue;
        const variable = bindingVariable(specifier.local, meaning);
        const key = variable && keyOf.get(variable);
        if (!key) continue;
        const id = unitAt(units, specifier.start);
        const exported = { binding: key, name: specifier.local.name, exported: exportedName(specifier.exported) };
        if (id !== null) rows[id].exports.push(exported);
        exports.push(exported);
      }
    } else if (statement.type === "ExportDefaultDeclaration") {
      const declaration = statement.declaration;
      const identifier = declaration.id;
      const variable = identifier && bindingVariable(identifier, meaning);
      const key = variable && keyOf.get(variable);
      const id = unitAt(units, statement.start);
      if (key && id !== null) {
        const exported = { binding: key, name: identifier.name, exported: "default" };
        rows[id].exports.push(exported);
        exports.push(exported);
      }
    }
  }

  return { bytes: Buffer.byteLength(code, "utf8"), rows, exports };
}

export function declarationIndex(source) {
  return buildDeclarationIndex(parseModule(source, acorn.parse, eslintScope));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [file] = process.argv.slice(2);
  if (!file) throw new Error("usage: declaration_index <source.mjs>");
  process.stdout.write(`${JSON.stringify(declarationIndex(readFileSync(file, "utf8")))}\n`);
}
