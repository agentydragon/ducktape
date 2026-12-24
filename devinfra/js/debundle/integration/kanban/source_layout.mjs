// Plan a split of a published Rollup chunk that puts each application file back into its own module.
// The chunk's source map names the file behind each top-level unit.
import { SourceMap } from "node:module";
import { parse } from "acorn";

function* children(node) {
  for (const value of Object.values(node))
    for (const child of Array.isArray(value) ? value : [value]) if (typeof child?.type === "string") yield child;
}

/** The names a binding or assignment pattern writes. A member target writes no binding. */
function patternNames(pattern) {
  switch (pattern?.type) {
    case "Identifier":
      return [pattern.name];
    case "ObjectPattern":
      return pattern.properties.flatMap((property) => patternNames(property.value ?? property.argument));
    case "ArrayPattern":
      return pattern.elements.flatMap(patternNames);
    case "AssignmentPattern":
      return patternNames(pattern.left);
    case "RestElement":
      return patternNames(pattern.argument);
    default:
      return [];
  }
}

function assignedNames(node) {
  switch (node.type) {
    case "AssignmentExpression":
      return patternNames(node.left);
    case "UpdateExpression":
      return patternNames(node.argument);
    case "ForInStatement":
    case "ForOfStatement":
      return patternNames(node.left);
    default:
      return [];
  }
}

/** Every identifier spelled in `node`, and every name it assigns. A nested binding that reuses a top-level
 * name counts too: that adds an import nothing needs, or refuses the layout, and never hides a use. */
function mentions(node, found = { names: new Set(), assigned: new Set() }) {
  if (node.type === "Identifier") found.names.add(node.name);
  for (const name of assignedNames(node)) found.assigned.add(name);
  for (const child of children(node)) mentions(child, found);
  return found;
}

/** `web-ui/src/hooks/use-meta.ts` for a file of the application; `null` for a dependency or a generated helper. */
function applicationFile(source) {
  if (!source || source.includes("node_modules/") || source.includes("\0")) return null;
  return source.replace(/^(\.\.\/)+/, "").replace(/\?.*$/, "");
}

/** The original source of a position. A line without a mapping is a helper the bundler wrote. */
function originalSource(map, line, column) {
  const entry = map.findEntry(line - 1, column);
  return entry.generatedLine === line - 1 ? entry.originalSource : undefined;
}

/** Top-level units in Debundle's numbering: a statement, or one declarator of a variable declaration. */
function readUnits(program, map) {
  return program.body.flatMap((statement) =>
    (statement.type === "VariableDeclaration" ? statement.declarations : [statement]).map((node) => {
      const { line, column } = node.loc.start;
      return {
        declares: patternNames(node.id),
        bare: node.type === "VariableDeclarator" && node.init === null,
        file: applicationFile(originalSource(map, line, column)),
        // Imports and exports stay with the entry.
        fixed: /^(Import|Export)/.test(node.type),
        ...mentions(node),
      };
    })
  );
}

/** Consecutive units of one application file, or of the code between two application files. */
function consecutiveGroups(units) {
  const groups = [];
  for (const [index, unit] of units.entries()) {
    if (unit.fixed) continue;
    const last = groups.at(-1);
    if (last?.file === unit.file && last.units.at(-1) === index - 1) last.units.push(index);
    else groups.push({ file: unit.file, units: [index] });
  }
  return groups;
}

/** An importer cannot assign an imported binding, so an uninitialized `var` joins the one group that assigns it. */
function moveDeclarationsToWriters(units, groups) {
  const owner = new Map(groups.flatMap((group) => group.units.map((index) => [index, group])));
  for (const [index, unit] of units.entries()) {
    if (!unit.bare) continue;
    const [name] = unit.declares;
    const writers = new Set(
      units.flatMap((other, i) => (other.assigned.has(name) && owner.has(i) ? [owner.get(i)] : []))
    );
    const [writer] = writers;
    if (writers.size !== 1 || writer === owner.get(index)) continue;
    owner.get(index).units = owner.get(index).units.filter((i) => i !== index);
    writer.units = [...writer.units, index].sort((a, b) => a - b);
  }
  return groups.filter((group) => group.units.length > 0);
}

function nameTargets(groups, directory) {
  const seen = new Map();
  let rest = 0;
  for (const group of groups) {
    const stem = group.file?.replace(/\.[^./]+$/, "").replace(/[^\w./-]/g, "_") ?? `dependencies/${rest++}`;
    const part = (seen.get(stem) ?? 0) + 1;
    seen.set(stem, part);
    group.target = `${directory}/${stem}${part > 1 ? `.part${part}` : ""}.mjs`;
  }
}

/** The operations log that splits `chunk` in its original order, and the application files it separates. */
export function sourceLayout(chunk, text, sourceMap) {
  const program = parse(text, { ecmaVersion: "latest", sourceType: "module", locations: true });
  const units = readUnits(program, new SourceMap(sourceMap));
  const groups = moveDeclarationsToWriters(units, consecutiveGroups(units));
  nameTargets(groups, chunk.replace(/-[^-]*\.js$/, ""));
  const chunks = [
    ...new Set(program.body.flatMap(({ source }) => (source ? [source.value.replace(/^\.\//, "")] : []))),
  ];
  const declaredBy = new Map(
    groups.flatMap((group) => group.units.flatMap((index) => units[index].declares.map((name) => [name, group])))
  );
  const moves = groups.map((group, position) => {
    const used = new Set(
      group.units.flatMap((index) => [...units[index].names].map((name) => declaredBy.get(name))).filter(Boolean)
    );
    used.delete(group);
    // Importing the previous group first keeps the chunk's evaluation order.
    const previous = groups.slice(Math.max(position - 1, 0), position);
    const others = groups.filter((other) => used.has(other) && !previous.includes(other));
    return {
      source: chunk,
      target: group.target,
      units: group.units,
      importOrder: [...chunks, ...[...previous, ...others].map(({ target }) => target)],
    };
  });
  const last = moves.at(-1).target;
  const imports = { [chunk]: [...chunks, last, ...moves.slice(0, -1).map(({ target }) => target)] };
  return {
    operations: [{ op: "batch", moves, imports }],
    files: groups.flatMap(({ file, target }) => (file ? [{ file, target }] : [])),
  };
}
