import { EXPRESSIONS_PRECEDENCE, GENERATOR, NEEDS_PARENTHESES, generate } from "astring";
import { acorn, eslintScope } from "./parser.mjs";
import { needsPrintRange, parseModule, resolveIdentifiers } from "./scope_metadata.mjs";

function writeNode(node, state) {
  state.generator[node.type](node, state);
}

// Astring 1.9 reads `.name` for module export names and attribute keys, which
// Acorn can also represent as string Literals. Give it the printed literal.
function moduleName(node) {
  return node?.type === "Literal" ? { ...node, name: generate(node) } : node;
}

function parenthesized(expression) {
  return { type: "ParenthesizedExpression", expression };
}

function writeParenthesized(node, state) {
  state.write("(");
  writeNode(node.expression, state);
  state.write(")");
}

const expressionsPrecedence = {
  ...EXPRESSIONS_PRECEDENCE,
  ImportExpression: NEEDS_PARENTHESES,
  ParenthesizedExpression: EXPRESSIONS_PRECEDENCE.SequenceExpression,
};

// Each import() specifier a move rewrote keeps its original source range and its new spelling.
// `scanned` holds the specifiers of each callable already scanned against the same source, so a
// callable nested in another is walked once rather than once per enclosing callable.
function rewrittenSpecifiers(node, source, scanned, out = []) {
  if (Array.isArray(node)) {
    for (const child of node) rewrittenSpecifiers(child, source, scanned, out);
  } else if (node && typeof node === "object") {
    if (!needsPrintRange(node)) {
      if (
        node.type === "Literal" &&
        Number.isInteger(node.start) &&
        typeof node.raw === "string" &&
        source.slice(node.start, node.end) !== node.raw
      )
        out.push(node);
      for (const [key, child] of Object.entries(node))
        if (key !== "type") rewrittenSpecifiers(child, source, scanned, out);
      return out;
    }
    let own = scanned.get(node);
    if (own === undefined) {
      own = [];
      for (const [key, child] of Object.entries(node))
        if (key !== "type") rewrittenSpecifiers(child, source, scanned, own);
      scanned.set(node, own);
    }
    out.push(...own);
  }
  return out;
}

/** The source text of a callable with a source range, with its rewritten import() specifiers
 * and its renamed identifiers (`renamedIdentifiers`). Callers that print several callables of one
 * tree against the same `source` share one `scanned` map. */
export function callableText(node, source, identifiers, scanned) {
  const inside = identifiers.filter(({ start, end }) => start >= node.start && end <= node.end);
  let text = "";
  let at = node.start;
  for (const edit of [...rewrittenSpecifiers(node, source, scanned), ...inside].toSorted((a, b) => a.start - b.start)) {
    if (edit.start < at || edit.end > node.end) throw new Error("expected a rewrite inside the callable");
    text += source.slice(at, edit.start) + edit.raw;
    at = edit.end;
  }
  return text + source.slice(at, node.end);
}

/** A top-level class declaration's inner binding of its own name, which its heritage and body resolve. */
const classSelf = ({ scope }) =>
  scope.type === "class" && scope.block.type === "ClassDeclaration" && scope.upper.type === "module";

/** The source ranges of module-scope binding identifiers that `renames` (identity -> display) respells,
 * with a top-level class declaration's references to itself (`ESTree.ClassSelf`). */
export function renamedIdentifiers(source, renames) {
  if (Object.keys(renames).length === 0) return [];
  const parsed = parseModule(source, acorn.parse, eslintScope);
  const out = [];
  for (const [id, { cls, variable }] of resolveIdentifiers(parsed, () => true))
    if ((cls === "T" || (variable && classSelf(variable))) && Object.hasOwn(renames, id.name))
      out.push({ start: id.start, end: id.end, raw: renames[id.name] });
  return out;
}

export function printProgram(program, source, identifiers = []) {
  if (program.type !== "Program" || program.sourceType !== "module")
    throw new Error("expected an ESTree module Program");

  // ECMAScript exposes a callable's exact source, including comments and whitespace,
  // through Function.prototype.toString. The splitter moves these nodes intact, except
  // for import() specifiers it rewrote to request the same module from a new location.
  const scanned = new WeakMap();
  function writeCallable(node, state) {
    const { start, end } = node;
    if (!Number.isInteger(start) || !Number.isInteger(end) || start < 0 || end <= start || end > source.length)
      throw new Error(`expected a source range for ${node.type}`);
    state.write(callableText(node, source, identifiers, scanned));
  }

  const generator = {
    ...GENERATOR,
    FunctionDeclaration: writeCallable,
    FunctionExpression: writeCallable,
    ArrowFunctionExpression: writeCallable,
    ClassDeclaration: writeCallable,
    ClassExpression: writeCallable,
    MethodDefinition: writeCallable,
    ParenthesizedExpression: writeParenthesized,
    // A nested ChainExpression is an explicit short-circuit boundary.
    ChainExpression: writeParenthesized,
    ExpressionStatement(node, state) {
      const { expression } = node;
      // Keep ordinary string expressions out of a new directive prologue.
      const ordinaryString =
        node.directive === undefined && expression.type === "Literal" && typeof expression.value === "string";
      GENERATOR.ExpressionStatement.call(
        this,
        ordinaryString ? { ...node, expression: parenthesized(expression) } : node,
        state
      );
    },
    ImportExpression(node, state) {
      if (!node.options) {
        GENERATOR.ImportExpression.call(this, node, state);
        return;
      }
      state.write("import(");
      writeNode(node.source, state);
      state.write(", ");
      writeNode(node.options, state);
      state.write(")");
    },
    ImportDeclaration(node, state) {
      const specifiers = node.specifiers.map((specifier) =>
        specifier.type === "ImportSpecifier" ? { ...specifier, imported: moduleName(specifier.imported) } : specifier
      );
      GENERATOR.ImportDeclaration.call(this, { ...node, specifiers }, state);
    },
    ImportAttribute(node, state) {
      GENERATOR.ImportAttribute.call(this, { ...node, key: moduleName(node.key) }, state);
    },
    ExportNamedDeclaration(node, state) {
      const specifiers = node.specifiers.map((specifier) => ({
        ...specifier,
        local: moduleName(specifier.local),
        exported: moduleName(specifier.exported),
      }));
      GENERATOR.ExportNamedDeclaration.call(this, { ...node, specifiers }, state);
    },
    ExportAllDeclaration(node, state) {
      GENERATOR.ExportAllDeclaration.call(this, { ...node, exported: moduleName(node.exported) }, state);
    },
    ExportDefaultDeclaration(node, state) {
      const { declaration } = node;
      // Keep a function/class expression from being parsed as a declaration.
      const callableExpression = declaration.type === "FunctionExpression" || declaration.type === "ClassExpression";
      GENERATOR.ExportDefaultDeclaration.call(
        this,
        callableExpression ? { ...node, declaration: parenthesized(declaration) } : node,
        state
      );
    },
    ForOfStatement(node, state) {
      // An unparenthesized `async of` is reserved in a synchronous for-of head.
      const left =
        !node.await && node.left.type === "Identifier" && node.left.name === "async"
          ? parenthesized(node.left)
          : node.left;
      GENERATOR.ForOfStatement.call(this, { ...node, left }, state);
    },
  };
  const hashbang = program.hashbang === undefined ? "" : `${program.hashbang}\n`;
  return hashbang + generate(program, { generator, expressionsPrecedence });
}
