import { parse } from "acorn";

// Classify the whole initializer or expression, not an inferred failing step.
function construct(node) {
  if (node.type === "ObjectExpression" && node.properties.some((p) => p.value?.type === "NewExpression")) {
    return "object with new";
  }
  return node.type;
}

// Graph.unitRange and Acorn both use half-open UTF-16 spans, including for
// individual declarators inside an exported variable declaration.
export function indexConstructs(source) {
  const index = new Map();
  const { body } = parse(source, { ecmaVersion: "latest", sourceType: "module" });
  for (const statement of body) {
    const declaration = statement.type === "ExportNamedDeclaration" ? statement.declaration : statement;
    if (declaration?.type === "VariableDeclaration") {
      for (const item of declaration.declarations) {
        index.set(`${item.start}:${item.end}`, construct(item.init ?? item));
      }
    } else {
      index.set(`${statement.start}:${statement.end}`, construct(statement.expression ?? statement));
    }
  }
  return index;
}
