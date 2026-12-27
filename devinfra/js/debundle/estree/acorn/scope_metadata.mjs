// Shared scope facts for the translation frontend and annotated ESTree.
// The parser and eslint-scope remain trusted; this module does not resolve names itself.

/** Enumerate units for the external JS model and diagnostics. Array indices are source ordinals,
 * including imports and export lists. Keep the original identifier nodes for scope lookup. */
export function topLevelStatements(program) {
  return program.body.flatMap((statement) => {
    const exported = statement.type === "ExportNamedDeclaration" && statement.declaration;
    const list = exported || statement;
    if (
      list.type !== "VariableDeclaration" ||
      list.declarations.length < 2 ||
      !["var", "let", "const"].includes(list.kind)
    )
      return [
        {
          node: statement,
          start: statement.start,
          end: statement.end,
        },
      ];
    return list.declarations.map((declarator) => {
      const declaration = { ...list, declarations: [declarator] };
      return {
        node: exported ? { ...statement, declaration } : declaration,
        start: declarator.start,
        end: declarator.end,
      };
    });
  });
}

// eslint-scope can resolve an arguments reference in a parameter initializer
// past its implicit binding, which has no source-level definition. Strict modules
// cannot declare arguments explicitly. Every ordinary function supplies the
// binding, and intervening arrows inherit it.
function resolvedVariable(ref) {
  if (ref.identifier.name === "arguments") {
    for (let scope = ref.from; scope; scope = scope.upper) {
      if (scope.type === "function" && scope.block.type !== "ArrowFunctionExpression")
        return scope.set.get("arguments");
    }
  }
  return ref.resolved;
}

/** The live lexical cells an opaque deferred body closes over, in source-reference order. */
export function opaqueCaptureNames(scope) {
  const captures = scope.through.filter((ref) => {
    if (ref.identifier.name !== "arguments") return ref.resolved && ref.resolved.scope.type !== "global";
    const binding = resolvedVariable(ref);
    if (!binding) return false;
    for (let outer = scope.upper; outer; outer = outer.upper) if (outer === binding.scope) return true;
    return false;
  });
  return [
    ...new Set(captures.sort((a, b) => a.identifier.start - b.identifier.start).map((ref) => ref.identifier.name)),
  ];
}

/** The ESTree and (when requested) scope manager for one JavaScript module.
 * Scope references point to identifier objects in this exact tree. */
export function parseModule(code, parse, analyzer = null, scopeOptions = {}) {
  const ast = parse(code, { ecmaVersion: "latest", sourceType: "module", ranges: true });
  // eslint-scope's default visit covers the specifier, while import options also run in this scope. Otherwise one direct
  // `eval` would leave every name of the module unresolved, although in strict code it declares nothing outside itself.
  const scopes =
    analyzer?.analyze(ast, {
      ecmaVersion: 2022,
      sourceType: "module",
      ignoreEval: true,
      childVisitorKeys: { ImportExpression: ["source", "options"] },
      ...scopeOptions,
    }) ?? null;
  return { code, ast, scopes };
}

/** Identifier node -> what it means. `isExternal(source)` identifies external imports. */
export function resolveIdentifiers({ scopes }, isExternal) {
  const meaning = new Map();
  const classOf = (variable) => {
    if (!variable) return "G";
    const definition = variable.defs[0];
    if (definition?.type === "ImportBinding" && isExternal(String(definition.parent.source.value))) return "V";
    return variable.scope.type === "module" ? "T" : variable.scope.type === "global" ? "G" : "L";
  };
  for (const scope of scopes.scopes) {
    for (const variable of scope.variables) {
      const declaresModuleBinding =
        variable.scope.type === "module" && variable.defs.some((d) => d.type !== "ImportBinding");
      for (const id of variable.identifiers)
        if (!meaning.has(id)) meaning.set(id, { cls: classOf(variable), variable, declares: declaresModuleBinding });
    }
    for (const ref of scope.references) {
      if (meaning.has(ref.identifier)) continue;
      const variable = resolvedVariable(ref);
      meaning.set(ref.identifier, { cls: classOf(variable), variable, declares: false });
    }
  }
  return meaning;
}

const codePointList = (text) => Array.from(text, (c) => c.codePointAt(0).toString(16)).join(",");

export function literalKey(node) {
  if (node.regex) {
    // Both the key and pattern would lose the same surrogate in Lean's JSON
    // decoder, so comparing them after decoding cannot protect .source.
    if (!node.regex.pattern.isWellFormed()) throw new Error("RegExp pattern contains an isolated UTF-16 surrogate");
    return `r:${node.regex.pattern}/${node.regex.flags}`;
  }
  if (node.bigint !== undefined) return `bi:${node.bigint}`;
  if (node.value === null) return "null";
  // Lean's JSON decoder replaces isolated surrogates with U+FFFD. Keep a
  // distinct, lossless key that string lowering reads as UTF-16 code units.
  if (typeof node.value === "string" && !node.value.isWellFormed()) return `s16:${codePointList(node.value)}`;
  return `${{ string: "s", number: "n", boolean: "b" }[typeof node.value]}:${node.value}`;
}

const POSITION_FIELDS = new Set(["start", "end", "loc", "range"]);
const PRINTED_FROM_SOURCE = new Set([
  "FunctionDeclaration",
  "FunctionExpression",
  "ArrowFunctionExpression",
  "ClassDeclaration",
  "ClassExpression",
  "MethodDefinition",
]);

export const needsPrintRange = (node) =>
  PRINTED_FROM_SOURCE.has(node.type) ||
  (node.type === "Property" && (node.method || node.kind === "get" || node.kind === "set"));

function literalValue(node) {
  if (node.regex) return null;
  if (typeof node.value === "bigint" || (typeof node.value === "number" && !Number.isFinite(node.value)))
    return String(node.value);
  return node.value;
}

function annotate(node, meaning, unitRanges, binders, legacy, scopes) {
  if (Array.isArray(node)) return node.map((child) => annotate(child, meaning, unitRanges, binders, legacy, scopes));
  if (node === null || typeof node !== "object") return node;
  const keepRange = unitRanges.has(node) || (!legacy && needsPrintRange(node));
  const out = keepRange ? { start: node.start, end: node.end } : {};
  if (node.type === "Literal") {
    out.type = node.type;
    out.lit = literalKey(node);
    if (!legacy) {
      out.raw = node.raw;
      out.value = literalValue(node);
      if (node.regex) out.regex = { ...node.regex };
      if (node.bigint !== undefined) out.bigint = node.bigint;
    }
    return out;
  }
  for (const [key, value] of Object.entries(node)) {
    if (!POSITION_FIELDS.has(key)) out[key] = annotate(value, meaning, unitRanges, binders, legacy, scopes);
  }
  // A move rewrites a literal import() specifier inside a callable printed from source.
  if (!legacy && node.type === "ImportExpression" && node.source.type === "Literal")
    Object.assign(out.source, { start: node.source.start, end: node.source.end });
  if (node.type === "TemplateElement" && typeof node.value.cooked === "string" && !node.value.cooked.isWellFormed()) {
    out.value = { ...out.value, cooked: codePointList(node.value.cooked) };
    out.cookedWellFormed = false;
  }
  if (node.type === "TemplateElement" && !node.value.raw.isWellFormed()) out.rawWellFormed = false;
  if (node.type === "Identifier") {
    const m = meaning.get(node);
    if (m) {
      out.k = m.cls;
      if (m.cls === "L") {
        if (!binders.has(m.variable)) binders.set(m.variable, binders.size);
        out.b = binders.get(m.variable);
      }
      if (m.declares) out.d = 1;
    }
  }
  if (scopes && ["FunctionDeclaration", "FunctionExpression", "ArrowFunctionExpression"].includes(node.type)) {
    const scope = scopes.acquire(node, true);
    if (scope) out.opaqueCaptures = opaqueCaptureNames(scope);
  }
  return out;
}

/** Preserve the Program's syntax with scope annotations and JSON-safe literals. Retain Acorn's
 * UTF-16 offsets for the units, for functions, methods and classes whose source is observable, and
 * for literal import() specifiers. */
export function annotateProgram(
  { code, ast, scopes },
  meaning,
  { legacy = false, includeOpaqueCaptures = false } = {}
) {
  const unitRanges = new Set(ast.body);
  for (const statement of ast.body) {
    const declaration = statement.type === "ExportNamedDeclaration" ? statement.declaration : statement;
    if (declaration?.type === "VariableDeclaration") {
      for (const declarator of declaration.declarations) unitRanges.add(declarator);
    }
  }
  const program = {
    ...annotate(ast, meaning, unitRanges, new Map(), legacy, includeOpaqueCaptures ? scopes : null),
    sourceText: code,
  };
  if (!legacy) program.annotationVersion = 2;
  return program;
}
