// Binding identities come from Lean. Track the source units that declare,
// write or read each module cell, including uses inside nested functions.
export function moduleBindings(units) {
  const bindings = new Map();
  function visit(node, unit, access = "read") {
    if (!node || typeof node !== "object") return;
    if (node.type === "Identifier" && node.k === "T") {
      if (!bindings.has(node.name))
        bindings.set(node.name, { declarations: new Set(), writes: new Set(), reads: new Set() });
      const binding = bindings.get(node.name);
      if (node.d === 1) binding.declarations.add(unit);
      else {
        if (access !== "read") binding.writes.add(unit);
        if (access !== "write") binding.reads.add(unit);
      }
      return;
    }
    if (node.type === "AssignmentExpression" || node.type === "ForInStatement" || node.type === "ForOfStatement") {
      visit(node.left, unit, node.operator && node.operator !== "=" ? "both" : "write");
      visit(node.right, unit);
      visit(node.body, unit);
      return;
    }
    if (node.type === "UpdateExpression") return visit(node.argument, unit, "both");
    if (node.type === "ArrayPattern" || node.type === "ObjectPattern")
      throw new Error("unexpected destructuring in the pinned Acorn bundle");
    // Even on the left of an assignment, a member access reads its base and computed key.
    for (const child of Object.values(node)) visit(child, unit);
  }
  units.forEach(({ node }, unit) => visit(node, unit));
  return bindings;
}
