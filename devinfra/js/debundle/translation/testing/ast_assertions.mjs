// The ESTree shape used when translator tests compare emitted statements with source units.

const IGNORED_AST_FIELDS = new Set(["start", "end", "range", "loc", "sourceText"]);

export function astShape(node) {
  if (Array.isArray(node)) return node.map(astShape);
  if (node === null || typeof node !== "object") return typeof node === "bigint" ? { bigintValue: String(node) } : node;
  return Object.fromEntries(
    Object.entries(node)
      .filter(([key]) => !IGNORED_AST_FIELDS.has(key) && !(node.type === "Literal" && key === "raw"))
      .map(([key, value]) => [key, astShape(value)])
  );
}
