// The interface of an unchanged graph module, for its opaque stand-in
// (EsmSplit/CoreJS/StandIn.lean). The module body is parsed and scoped but
// dumped only for declaration-only providers that might define the field helper.
import { dumpParsed } from "./annotated_estree.mjs";
import { acorn, eslintScope } from "./parser.mjs";
import { parseModule } from "./scope_metadata.mjs";

const strip = (node) => Object.fromEntries(Object.entries(node).filter(([key]) => key !== "start" && key !== "end"));

function specifier(node) {
  const out = { type: node.type, local: strip(node.local) };
  if (node.imported) out.imported = strip(node.imported);
  return out;
}

function importDeclaration(node) {
  return {
    type: node.type,
    source: strip(node.source),
    specifiers: node.specifiers.map(specifier),
    attributes: node.attributes ?? [],
  };
}

const exportedName = (node) => (node.type === "Literal" ? node.value : node.name);

/** Visible arity: parameters before the first default or rest parameter. */
function arity(fn) {
  const cut = fn.params.findIndex((p) => p.type === "AssignmentPattern" || p.type === "RestElement");
  return cut === -1 ? fn.params.length : cut;
}

/** Relative string-literal `import()` requests and whether `import()` or `import.meta` occurs. */
function locationUses(ast) {
  const uses = { dependent: false, dynamicImports: [] };
  const visit = (node) => {
    if (Array.isArray(node)) return node.forEach(visit);
    if (!node || typeof node !== "object" || typeof node.type !== "string") return;
    if (node.type === "ImportExpression") {
      uses.dependent = true;
      if (node.source.type === "Literal") {
        if (typeof node.source.value !== "string") throw new Error("expected a string literal");
        const request = node.source.value;
        if (request.startsWith("./") || request.startsWith("../")) uses.dynamicImports.push(request);
      }
    }
    if (node.type === "MetaProperty" && node.meta.name === "import") uses.dependent = true;
    for (const [key, value] of Object.entries(node)) if (key !== "type") visit(value);
  };
  visit(ast.body);
  return uses;
}

export function summarize(source) {
  const parsed = parseModule(source, acorn.parse, eslintScope);
  const { ast, scopes } = parsed;
  const moduleScope = scopes.acquire(ast, true);
  const imports = [];
  const exports = [];
  for (const statement of ast.body) {
    switch (statement.type) {
      case "ImportDeclaration":
        imports.push(importDeclaration(statement));
        break;
      case "ExportAllDeclaration":
        throw new Error("unsupported re-export from another module");
      case "ExportNamedDeclaration":
        if (statement.source) throw new Error("unsupported re-export from another module");
        if (statement.declaration) {
          // A function's declared variables include its parameters.
          for (const variable of scopes.getDeclaredVariables(statement.declaration))
            if (variable.scope === moduleScope) exports.push([variable.name, variable.name]);
        } else {
          for (const spec of statement.specifiers) exports.push([exportedName(spec.exported), spec.local.name]);
        }
        break;
      case "ExportDefaultDeclaration": {
        const d = statement.declaration;
        if (!["FunctionDeclaration", "ClassDeclaration"].includes(d.type) || !d.id)
          throw new Error("unsupported anonymous default export in a stand-in");
        exports.push(["default", d.id.name]);
        break;
      }
    }
  }
  const decls = [];
  const funs = [];
  const free = [];
  const writtenImports = [];
  for (const variable of moduleScope.variables) {
    const kinds = new Set(variable.defs.map((d) => d.type));
    if (kinds.has("ImportBinding")) {
      if (variable.references.length) free.push(variable.name);
      if (variable.references.some((ref) => ref.isWrite())) writtenImports.push(variable.name);
      continue;
    }
    if (kinds.has("FunctionName")) {
      // A redeclared function keeps its last declaration's object; the stand-in
      // hoists exactly one function per name.
      if (variable.defs.length !== 1) throw new Error(`redeclared function ${variable.name} in a stand-in`);
      const fn = variable.defs[0].node;
      const kind = fn.generator ? (fn.async ? "asyncGenerator" : "generator") : fn.async ? "async" : "ordinary";
      funs.push({ name: variable.name, length: arity(fn), kind });
      continue;
    }
    const def = variable.defs[0];
    decls.push([variable.name, def.type === "ClassName" ? "let" : def.parent.kind]);
  }
  const helperCandidate =
    ast.body.every(
      (n) =>
        n.type === "ImportDeclaration" ||
        n.type === "VariableDeclaration" ||
        (n.type === "ExportNamedDeclaration" && !n.declaration)
    ) &&
    ast.body.some((n) =>
      n.declarations?.some(
        ({ init }) =>
          init?.type === "MemberExpression" &&
          !init.computed &&
          !init.optional &&
          init.object.name === "Object" &&
          init.property.name === "defineProperty"
      )
    );
  const helperProgram = helperCandidate ? dumpParsed(parsed, { includeOpaqueCaptures: true }) : undefined;
  free.sort();
  return {
    imports,
    exports,
    decls,
    funs,
    free,
    writtenImports,
    ...locationUses(ast),
    sourceText: source,
    helperProgram,
  };
}
