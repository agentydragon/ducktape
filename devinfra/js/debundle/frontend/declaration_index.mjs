import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import * as acorn from "acorn";
import * as eslintScope from "eslint-scope";
import { parseModule, resolveIdentifiers, topLevelStatements } from "./scope_metadata.mjs";

function unitAt(units, position) {
  let low = 0;
  let high = units.length;
  while (low < high) {
    const middle = (low + high) >>> 1;
    const { start, end } = units[middle];
    if (position < start) high = middle;
    else if (position >= end) low = middle + 1;
    else return middle;
  }
  return null;
}

function bindingVariable(node, meaning) {
  return meaning.get(node)?.variable ?? null;
}

function exportedName(node) {
  return node.name ?? node.value;
}

function bindingIdentifiers(node) {
  if (!node) return [];
  if (node.type === "Identifier") return [node];
  if (node.type === "RestElement") return bindingIdentifiers(node.argument);
  if (node.type === "AssignmentPattern") return bindingIdentifiers(node.left);
  if (node.type === "ArrayPattern") return node.elements.flatMap(bindingIdentifiers);
  if (node.type === "ObjectPattern")
    return node.properties.flatMap((property) =>
      bindingIdentifiers(property.type === "RestElement" ? property.argument : property.value)
    );
  return [];
}

function utf8Offsets(code, offsets) {
  const requested = new Set(offsets);
  const result = new Map([[0, 0]]);
  let position = 0;
  let bytes = 0;
  while (position < code.length) {
    const first = code.charCodeAt(position);
    if (first >= 0xd800 && first <= 0xdbff && position + 1 < code.length) {
      const second = code.charCodeAt(position + 1);
      if (second >= 0xdc00 && second <= 0xdfff) {
        position += 2;
        bytes += 4;
      } else {
        position += 1;
        bytes += 3;
      }
    } else {
      const width = first >= 0xdc00 && first <= 0xdfff ? 3 : first <= 0x7f ? 1 : first <= 0x7ff ? 2 : 3;
      position += 1;
      bytes += width;
    }
    if (requested.has(position)) result.set(position, bytes);
  }
  return result;
}

/** Build a source-unit dependency index from the frontend parser and resolver. */
export function buildDeclarationIndex(parsed) {
  const { code, ast } = parsed;
  const meaning = resolveIdentifiers(parsed, () => true);
  const units = topLevelStatements(ast);
  const byteOffsets = utf8Offsets(
    code,
    units.flatMap(({ start, end }) => [start, end])
  );
  const variables = parsed.scopes.scopes
    .flatMap((scope) => scope.variables)
    .filter((variable) => variable.scope.type !== "global" && variable.defs.length > 0)
    .sort((left, right) => {
      const a = left.identifiers[0]?.start ?? Number.MAX_SAFE_INTEGER;
      const b = right.identifiers[0]?.start ?? Number.MAX_SAFE_INTEGER;
      return a - b;
    });
  const keyOf = new Map(variables.map((variable, index) => [variable, `b${index}`]));
  const definitions = new Map(
    variables.map((variable) => [variable, new Set(variable.defs.map((definition) => definition.name))])
  );
  const firstDeclarationUnit = new Map();
  for (const variable of variables) {
    const key = keyOf.get(variable);
    const declarations = variable.defs
      .map((definition) => definition.name)
      .filter((identifier) => unitAt(units, identifier.start) !== null)
      .sort((left, right) => left.start - right.start);
    if (declarations.length > 0) {
      firstDeclarationUnit.set(key, unitAt(units, declarations[0].start));
    }
  }
  const rows = units.map(({ start, end }, id) => ({
    id,
    start,
    end,
    byteStart: byteOffsets.get(start),
    byteLength: byteOffsets.get(end) - byteOffsets.get(start),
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
      if (id === null || !definitions.get(variable).has(identifier)) continue;
      rows[id].bindings.push({ key, name: identifier.name, start: identifier.start, scope: variable.scope.type });
    }
  }

  for (const scope of parsed.scopes.scopes) {
    for (const reference of scope.references) {
      const variable = meaning.get(reference.identifier)?.variable;
      const key = variable && keyOf.get(variable);
      const id = unitAt(units, reference.identifier.start);
      if (!key || id === null) continue;
      const access = { binding: key, name: reference.identifier.name, start: reference.identifier.start };
      if (!reference.init) users.get(key).add(id);
      if (reference.isRead()) {
        rows[id].reads.push(access);
      }
      if (reference.isWrite()) rows[id].writes.push({ ...access, readsPrevious: reference.isRead() });
    }
  }

  for (const row of rows) {
    const seen = new Set();
    row.users = row.bindings.flatMap(({ key }) => {
      if (seen.has(key) || firstDeclarationUnit.get(key) !== row.id) return [];
      seen.add(key);
      return [{ binding: key, units: [...users.get(key)].sort((a, b) => a - b) }];
    });
    const seenWrites = new Set();
    row.writes = row.writes.filter((write) => {
      const identity = `${write.binding}:${write.start}:${write.readsPrevious}`;
      if (seenWrites.has(identity)) return false;
      seenWrites.add(identity);
      return true;
    });
  }

  const exports = [];
  for (const statement of ast.body) {
    if (statement.type === "ExportNamedDeclaration") {
      if (statement.declaration) {
        const declarations =
          statement.declaration.type === "VariableDeclaration"
            ? statement.declaration.declarations.flatMap(({ id }) => bindingIdentifiers(id))
            : statement.declaration.id
              ? [statement.declaration.id]
              : [];
        for (const identifier of declarations) {
          const id = unitAt(units, identifier.start);
          if (id !== null) {
            const variable = bindingVariable(identifier, meaning);
            const key = variable && keyOf.get(variable);
            if (key && definitions.get(variable).has(identifier)) {
              const exported = { binding: key, name: identifier.name, exported: identifier.name, live: true };
              rows[id].exports.push(exported);
              exports.push(exported);
            }
          }
        }
      }
      for (const specifier of statement.specifiers) {
        if (statement.source) continue;
        const variable = bindingVariable(specifier.local, meaning);
        const key = variable && keyOf.get(variable);
        if (!key) continue;
        const id = unitAt(units, specifier.start);
        const exported = {
          binding: key,
          name: specifier.local.name,
          exported: exportedName(specifier.exported),
          live: true,
        };
        if (id !== null) rows[id].exports.push(exported);
        exports.push(exported);
      }
    } else if (statement.type === "ExportDefaultDeclaration") {
      const declaration = statement.declaration;
      const isSnapshot = declaration.type === "Identifier";
      const identifier = isSnapshot
        ? declaration
        : ["FunctionDeclaration", "ClassDeclaration"].includes(declaration.type)
          ? declaration.id
          : null;
      const variable = identifier && bindingVariable(identifier, meaning);
      const key = variable && keyOf.get(variable);
      const id = unitAt(units, statement.start);
      if (key && id !== null) {
        const exported = { binding: key, name: identifier.name, exported: "default", live: !isSnapshot };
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
