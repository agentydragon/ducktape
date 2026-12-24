import { acorn, eslintScope } from "../../frontend/parser.mjs";
import { parseModule, topLevelStatements } from "../../frontend/scope_metadata.mjs";

// The scope manager indexes identifiers by UTF-16 offset. Search the original
// ranges, including the individual pieces of a packed declaration.
function ordinalAt(spans, offset) {
  let lo = 0;
  let hi = spans.length;
  while (lo < hi) {
    const mid = Math.floor((lo + hi) / 2);
    if (spans[mid].end <= offset) lo = mid + 1;
    else hi = mid;
  }
  if (!spans[lo] || spans[lo].start > offset) throw new Error(`identifier outside a unit at offset ${offset}`);
  return lo;
}

function sourceUnits(code, spans) {
  // Convert each gap and span once. Re-encoding every prefix costs quadratic
  // time on a large minified module.
  let cursor = 0;
  let byte = 0;
  let statement = -1;
  let first = 0;
  return spans.map(({ node, start, end }, ordinal) => {
    if (node.start !== spans[ordinal - 1]?.node.start) {
      statement++;
      first = ordinal;
    }
    const declaration = node.declaration ?? node;
    const metadata =
      node.type === "ImportDeclaration" ||
      node.type === "ExportAllDeclaration" ||
      (node.type === "ExportNamedDeclaration" && !node.declaration);
    const startByte = byte + Buffer.byteLength(code.slice(cursor, start));
    const bytes = Buffer.byteLength(code.slice(start, end));
    cursor = end;
    byte = startByte + bytes;
    return {
      ordinal,
      statement,
      declarator: declaration.type === "VariableDeclaration" ? ordinal - first : null,
      kind: declaration.type,
      metadata,
      startByte,
      bytes,
      bindings: [],
      refs: [],
      writes: [],
      owner: null,
    };
  });
}

function applyMoves(units, verdict, source) {
  if (verdict.status !== "accepted" || verdict.scope !== "files")
    throw new Error("expected an accepted Debundle file verdict");
  // An authored chunk with no moves appears only in layoutDecisions.
  let found = verdict.layoutDecisions?.chunks.some((chunk) => chunk.file === source);
  for (const move of verdict.moves ?? []) {
    if (typeof move.source !== "string") throw new Error("missing move source");
    if (move.source !== source) continue;
    found = true;
    if (typeof move.owner !== "string" || !move.owner || !Array.isArray(move.units))
      throw new Error(`invalid move for ${source}`);
    for (const ordinal of move.units) {
      if (!Number.isSafeInteger(ordinal) || !units[ordinal] || units[ordinal].metadata)
        throw new Error(`invalid executable ordinal ${ordinal} in ${source}`);
      if (units[ordinal].owner !== null) throw new Error(`duplicate move for ${source} unit ${ordinal}`);
      units[ordinal].owner = move.owner;
    }
  }
  if (!found) throw new Error(`no verdict source ${source}, check --source`);
}

function indexReferences(units, spans, moduleScope) {
  for (const variable of moduleScope.variables) {
    const providers = new Set();
    for (const id of variable.identifiers) providers.add(ordinalAt(spans, id.start));
    if (!providers.size) continue;
    for (const ordinal of providers) units[ordinal].bindings.push(variable.name);
    const readers = new Set();
    const writers = new Set();
    for (const ref of variable.references) {
      // eslint-scope also reports declaration initializers as writes.
      if (ref.init) continue;
      const ordinal = ordinalAt(spans, ref.identifier.start);
      if (ref.isRead()) readers.add(ordinal);
      if (ref.isWrite()) writers.add(ordinal);
    }
    const edge = { name: variable.name, providers: [...providers] };
    for (const ordinal of readers) units[ordinal].refs.push(edge);
    for (const ordinal of writers) units[ordinal].writes.push(edge);
  }
}

function unclaimed(unit) {
  return unit.owner === null && !unit.metadata;
}

function rankProviders(units) {
  const candidates = new Map();
  for (const unit of units) {
    if (unclaimed(unit) && unit.bindings.length)
      candidates.set(unit.ordinal, { ordinal: unit.ordinal, readerBytes: 0, readers: [] });
  }
  for (const reader of units) {
    if (!unclaimed(reader)) continue;
    // A destructuring provider may supply several names to the same reader.
    for (const ordinal of new Set(reader.refs.flatMap((ref) => ref.providers))) {
      const provider = candidates.get(ordinal);
      if (!provider || ordinal === reader.ordinal) continue;
      provider.readers.push(reader.ordinal);
      provider.readerBytes += reader.bytes;
    }
  }
  return [...candidates.values()].sort((a, b) => b.readerBytes - a.readerBytes || a.ordinal - b.ordinal);
}

export function inventory(code, source, verdict) {
  const { ast, scopes } = parseModule(code, acorn.parse, eslintScope);
  const spans = topLevelStatements(ast);
  const units = sourceUnits(code, spans);
  if (verdict !== undefined) applyMoves(units, verdict, source);
  indexReferences(units, spans, scopes.acquire(ast, true));
  let movedBytes = 0;
  let unclaimedBytes = 0;
  for (const unit of units) {
    if (unclaimed(unit)) unclaimedBytes += unit.bytes;
    else if (unit.owner !== null) movedBytes += unit.bytes;
  }
  return {
    source,
    verdictMode: verdict?.mode ?? null,
    fileBytes: Buffer.byteLength(code),
    movedBytes,
    unclaimedBytes,
    providers: rankProviders(units),
    units,
  };
}
