// ESTree transport for LowerSplit's printer, input migration and declaration checker.
import { createHash } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { isDeepStrictEqual } from "node:util";
import { dumpParsed } from "./annotated_estree.mjs";
import { acorn, dump, eslintScope, loadSnapshot } from "./parser.mjs";
import { callableText, renamedIdentifiers } from "./print.mjs";
import { literalKey, needsPrintRange, parseModule, topLevelStatements } from "./scope_metadata.mjs";
import { summarize } from "./stand_in_summary.mjs";

const linkedAnnotations = { includeOpaqueCaptures: true };

const linkedProgram = (source) => dump(source, linkedAnnotations);
const utf8 = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });

function writtenImportNames(parsed) {
  const scope = parsed.scopes.acquire(parsed.ast, true);
  // References on the import variable include nested captures. This also
  // covers exact syntax retained for callables that CoreJS cannot lower.
  return scope.variables
    .filter(
      (variable) =>
        variable.defs.some((d) => d.type === "ImportBinding") && variable.references.some((ref) => ref.isWrite())
    )
    .map((variable) => variable.name);
}

function readOutputProgram(source) {
  const parsed = parseModule(source, acorn.parse, eslintScope);
  return { program: dumpParsed(parsed, linkedAnnotations), writtenImports: writtenImportNames(parsed) };
}

const hashbangLine = (text) => (text.startsWith("#!") ? { hashbang: text.split(/[\r\n\u2028\u2029]/, 1)[0] } : {});

function readProgram(file, parse, expectedHash) {
  try {
    const bytes = fs.readFileSync(file);
    if (expectedHash !== undefined && createHash("sha256").update(bytes).digest("hex") !== expectedHash)
      throw new Error("resolved placement source_sha256 differs from source bytes");
    return parse(utf8.decode(bytes));
  } catch (error) {
    throw new Error(`${file}: ${error.message}`);
  }
}

function* moduleFiles(root, dir = root) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const file = path.join(dir, entry.name);
    if (entry.isDirectory()) yield* moduleFiles(root, file);
    else if (entry.isFile()) yield [path.relative(root, file), file];
    else throw new Error(`expected a regular module file at ${file}`);
  }
}

function outputPath(dir, name) {
  const root = path.resolve(dir);
  const file = path.resolve(root, name);
  const escapes = (relative) => path.isAbsolute(relative) || relative === ".." || relative.startsWith(`..${path.sep}`);
  if (file === root || path.isAbsolute(name) || escapes(path.relative(root, file)))
    throw new Error(`invalid output module path: ${name}`);
  for (let component = file; component !== root; component = path.dirname(component)) {
    if (fs.lstatSync(component, { throwIfNoEntry: false })?.isSymbolicLink()) {
      if (escapes(path.relative(fs.realpathSync(root), fs.realpathSync(component))))
        throw new Error(`output module path follows a symbolic link outside its output directory: ${name}`);
    }
  }
  return file;
}

const readJson = (file) => JSON.parse(fs.readFileSync(file, "utf8"));
const writeJson = (file, value) => fs.writeFileSync(file, JSON.stringify(value));

const ignoredAstFields = new Set(["start", "end", "loc", "range"]);
function callableSource(node, source, description, identifiers, scanned) {
  if (
    !Number.isInteger(node.start) ||
    !Number.isInteger(node.end) ||
    node.start < 0 ||
    node.end <= node.start ||
    node.end > source.length
  )
    throw new Error(`${description}: expected source offsets for ${node.type}`);
  return callableText(node, source, identifiers, scanned);
}

// `scanned` is shared by every callable of one tree (`callableText`).
function comparableAst(node, source, description, identifiers, scanned, taggedTemplateQuasi = false) {
  if (Array.isArray(node))
    return node.map((child) => comparableAst(child, source, description, identifiers, scanned, taggedTemplateQuasi));
  if (!node || typeof node !== "object") return node;

  // The literal key retains the JavaScript value, including numeric type and
  // isolated surrogates that do not survive the Lean JSON round trip.
  const lit = node.type === "Literal" ? (node.lit ?? literalKey(node)) : undefined;
  const comparable = lit === undefined ? {} : { lit };
  if (needsPrintRange(node))
    comparable.callableSource = callableSource(node, source, description, identifiers, scanned);
  for (const [key, value] of Object.entries(node)) {
    const isAnnotation =
      (node.type === "Program" && (key === "sourceText" || key === "annotationVersion")) ||
      key === "opaqueCaptures" ||
      (lit !== undefined && (key === "raw" || key === "lit" || (key === "value" && lit.startsWith("s16:")))) ||
      (node.type === "Identifier" && ["k", "b", "d"].includes(key));
    if (ignoredAstFields.has(key) || isAnnotation) continue;
    if (node.type === "TemplateElement" && key === "value" && node.cookedWellFormed === false) {
      // The source spelling preserves the escapes that produced the ill-formed cooked text.
      comparable[key] = { raw: value.raw };
      continue;
    }
    if (node.type === "TemplateElement" && key === "value" && !taggedTemplateQuasi) {
      comparable[key] = { cooked: value.cooked };
      continue;
    }
    const childIsTaggedQuasi =
      (node.type === "TaggedTemplateExpression" && key === "quasi") ||
      (node.type === "TemplateLiteral" && taggedTemplateQuasi && key === "quasis");
    comparable[key] = comparableAst(value, source, description, identifiers, scanned, childIsTaggedQuasi);
  }
  return comparable;
}

function readMap(file, description) {
  const value = readJson(file);
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new Error(`expected a ${description} object at ${file}`);
  return value;
}

function checkOutput(manifestPath, dir, checkedPath) {
  const parts = readMap(manifestPath, "output manifest").parts.map(({ programsFile, ...part }) =>
    programsFile === undefined ? part : { ...part, programs: readMap(programsFile, "program manifest") }
  );
  if (!fs.lstatSync(dir).isDirectory()) throw new Error(`expected a module directory at ${dir}`);

  const wanted = new Set();
  for (const { programs } of parts) {
    for (const name of Object.keys(programs)) {
      if (wanted.has(name)) throw new Error(`output module path collision: ${name}`);
      wanted.add(name);
    }
  }

  const actual = Object.fromEntries(moduleFiles(dir));
  const missing = [...wanted].filter((name) => !Object.hasOwn(actual, name)).sort();
  const unexpected = Object.keys(actual)
    .filter((name) => !wanted.has(name))
    .sort();
  if (missing.length || unexpected.length) {
    throw new Error(
      `output module set differs${missing.length ? `; missing: ${missing.join(", ")}` : ""}${unexpected.length ? `; unexpected: ${unexpected.join(", ")}` : ""}`
    );
  }

  const files = Object.create(null);
  for (const { programs, source, verbatim, reuseInputFacts, standIn, renames = {} } of parts) {
    const identifiers = verbatim ? [] : renamedIdentifiers(source, renames);
    for (const [name, ast] of Object.entries(programs)) {
      if (verbatim) {
        // The checker holds the annotated ESTree of these input bytes, so only
        // the facts it lacks are returned.
        const text = readProgram(actual[name], (bytes) => bytes);
        if (text !== source) throw new Error(`unchanged module ${name} differs from its input`);
        if (reuseInputFacts) {
          files[name] = {};
          continue;
        }
        // A stand-in's interface, including its import writes, came from the
        // summary of these input bytes.
        const writtenImports = standIn ? [] : writtenImportNames(parseModule(text, acorn.parse, eslintScope));
        files[name] = { ...hashbangLine(text), writtenImports };
        continue;
      }
      const { program: parsed, writtenImports } = readProgram(actual[name], readOutputProgram);
      Object.assign(parsed, hashbangLine(parsed.sourceText));
      files[name] = { ...parsed, writtenImports };
      const planned = comparableAst(ast, source, `manifest module ${name}`, identifiers, new WeakMap());
      const observed = comparableAst(parsed, parsed.sourceText, `output module ${name}`, [], new WeakMap());
      if (isDeepStrictEqual(planned, observed)) continue;

      // Lean splits module-level declarations into ordered units. Only a grouped
      // declaration can account for a difference under that operation.
      const hasGroup = observed.body.some((statement) => {
        const decl = statement.type === "ExportNamedDeclaration" ? statement.declaration : statement;
        return decl?.type === "VariableDeclaration" && decl.declarations.length > 1;
      });
      const units = (program) => ({ ...program, body: topLevelStatements(program).map(({ node }) => node) });
      if (!hasGroup || !isDeepStrictEqual(units(planned), units(observed)))
        throw new Error(`output module ${name} differs from its generated ESTree`);
    }
  }
  writeJson(checkedPath, { files });
}

try {
  const [mode, ...args] = process.argv.slice(2);
  if (mode === "--print") {
    const [manifest, dir, sourceFile, renamesFile] = args;
    const { printProgram } = await import("./print.mjs");
    const source = fs.readFileSync(sourceFile, "utf8");
    const identifiers = renamesFile === undefined ? [] : renamedIdentifiers(source, readJson(renamesFile));
    const modules = Object.entries(readJson(manifest)).map(([name, ast]) => ({
      file: outputPath(dir, name),
      code: printProgram(ast, source, identifiers),
    }));
    for (const { file, code } of modules) {
      fs.mkdirSync(path.dirname(file), { recursive: true });
      fs.writeFileSync(file, code);
    }
  } else if (mode === "--parse-sha256") {
    const [digest, input, output] = args;
    writeJson(output, readProgram(input, linkedProgram, digest));
  } else if (mode === "--parse") {
    const [input, output] = args;
    writeJson(output, readProgram(input, linkedProgram));
  } else if (mode === "--load-input") {
    const [input, output] = args;
    writeJson(output, loadSnapshot(readJson(input), linkedAnnotations));
  } else if (mode === "--check-output") {
    checkOutput(...args);
  } else if (mode === "--read-modules" || mode === "--summarize-modules") {
    // An optional map from module name to the SHA-256 its bytes must have.
    const [directory, names, output, digestsFile] = args;
    const root = fs.realpathSync(directory);
    const read = mode === "--read-modules" ? linkedProgram : summarize;
    const digests = new Map(digestsFile === undefined ? [] : Object.entries(readMap(digestsFile, "digest")));
    const modules = readJson(names).map((name) => {
      const file = outputPath(root, name);
      if (fs.realpathSync(file) !== file) throw new Error(`unsupported module alias: ${name}`);
      if (!fs.statSync(file).isFile()) throw new Error(`expected a regular module file: ${name}`);
      return [name, readProgram(file, read, digests.get(name))];
    });
    writeJson(output, Object.fromEntries(modules));
  } else throw new Error(`unknown mode: ${mode}`);
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
}
