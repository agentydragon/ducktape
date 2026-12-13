import assert from "node:assert/strict";
import path from "node:path";

// Native module bindings only. A closure reference requires an import too;
// it need not be an eager read or a barrier to a legal schedule.
export function bindingReferences(body) {
  const defs = new Map();
  const reads = [];
  function visit(node, i) {
    if (!node || typeof node !== "object") return;
    if (node.type === "Identifier" && node.k === "T") {
      if (node.d === 1) {
        assert(!defs.has(node.name), "ambiguous definition: " + node.name);
        defs.set(node.name, i);
      } else reads.push([i, node.name]);
    }
    for (const child of Object.values(node)) visit(child, i);
  }
  body.forEach(visit);

  return reads.map(([use, name]) => {
    assert(defs.has(name), "missing definition: " + name);
    return { use, name, definition: defs.get(name) };
  });
}

export function checkImports(program, file, order, edges) {
  const actual = program.body.filter((n) => n.type === "ImportDeclaration");
  const provider = (n) => path.posix.join(path.posix.dirname(file), n.source.value);
  assert.deepEqual(actual.map(provider), order, `import order: ${file}`);
  for (const statement of actual) {
    const to = provider(statement);
    const names = [...new Set(edges.filter((e) => e.from === file && e.to === to).map((e) => e.name))].sort();
    const pairs = statement.specifiers.map((s) => [s.imported.name, s.local.name]).sort();
    assert.deepEqual(
      pairs,
      names.map((n) => [n, n]),
      `import bindings: ${file} from ${to}`
    );
  }
  for (const edge of edges)
    if (edge.from === file) assert(order.includes(edge.to), `missing provider for ${edge.name}`);
}
