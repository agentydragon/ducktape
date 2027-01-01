import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { parseArgs } from "node:util";
import { parse } from "acorn";

const sha256 = (bytes) => createHash("sha256").update(bytes).digest("hex");

function dependencies(out, file, text, modules) {
  let body;
  try {
    ({ body } = parse(text, { ecmaVersion: "latest", sourceType: "module" }));
  } catch (error) {
    throw new Error(`${file}: ${error.message}`, { cause: error });
  }
  const requests = [];
  for (const node of body) {
    if (!["ImportDeclaration", "ExportNamedDeclaration", "ExportAllDeclaration"].includes(node.type) || !node.source)
      continue;
    const specifier = node.source.value;
    if (!specifier.startsWith("./") && !specifier.startsWith("../"))
      throw new Error(`${file}: unsupported static request ${specifier}`);
    const url = new URL(specifier, pathToFileURL(path.join(out, file)));
    const target = path.relative(out, fileURLToPath(url));
    if (!modules.has(target)) throw new Error(`${file}: missing static dependency ${specifier}`);
    requests.push(target);
  }
  return requests;
}

// Reverse breadth-first search gives one shortest witness even through cycles.
function pathsToRoots(importers, roots) {
  const next = new Map();
  for (const root of roots) {
    if (!importers.has(root)) throw new Error("unknown entry or vendor module: " + root);
    next.set(root, null);
  }
  for (const file of next.keys()) {
    for (const importer of importers.get(file)) {
      if (!next.has(importer)) next.set(importer, file);
    }
  }
  return next;
}

function ownership(verdict, originals) {
  const decisions = new Map();
  for (const { file, chunk, residualUnits, privateHelpers } of verdict.layoutDecisions.chunks) {
    if (!originals.has(file) || decisions.has(file)) throw new Error("invalid source chunk: " + file);
    const implicit = new Set([...residualUnits, ...privateHelpers.map(({ unit }) => unit)]);
    decisions.set(file, { chunk, implicit });
  }
  const units = new Map();
  for (const { source, chunk, owner, target, units: ordinals, members } of verdict.moves ?? []) {
    const decision = decisions.get(source);
    if (!decision || decision.chunk !== chunk || !owner) throw new Error("invalid move for " + source);
    const placement = { chunk, owner, target };
    const byUnit = units.get(source) ?? new Map();
    units.set(source, byUnit);
    for (const unit of ordinals) {
      if (!Number.isSafeInteger(unit) || unit < 0 || byUnit.has(unit))
        throw new Error(`invalid or duplicate unit ${source}#${unit}`);
      byUnit.set(unit, {
        placement,
        claims: decision.implicit.has(unit) ? null : Object.keys(members[unit] ?? {}).sort(),
      });
    }
  }
  return units;
}

function publication({ verdict, out, input }, vendors) {
  const { entry, mode, status, scope, frameMap } = verdict;
  if (
    status !== "accepted" ||
    scope !== "files" ||
    !["certified-startup", "equivalence-only"].includes(mode) ||
    !Array.isArray(verdict.layoutDecisions?.chunks)
  )
    throw new Error("expected an accepted authored file publication");
  if (!frameMap && !input) throw new Error("provide the original input directory or publish with --frame-map");
  const modules = new Set(verdict.modules);
  if (modules.size !== verdict.modules.length) throw new Error("duplicate published module");
  const originals = new Set(modules);
  for (const { target } of verdict.moves ?? []) {
    if (!originals.delete(target)) throw new Error("unknown or duplicate move target: " + target);
  }
  if (!originals.has(entry)) throw new Error("missing original entry: " + entry);
  const units = ownership(verdict, originals);
  const sources = new Map();
  const sizes = new Map();
  const importers = new Map([...modules].map((file) => [file, []]));
  for (const file of [...modules].sort()) {
    if (path.isAbsolute(file) || path.normalize(file) !== file || file.startsWith("../") || file === "..")
      throw new Error("expected a relative module path: " + file);
    const bytes = readFileSync(path.join(out, file));
    const text = bytes.toString("utf8");
    // FrameMap.build omits verbatim parts. Their published bytes are the input.
    if (frameMap) {
      const digest = sha256(bytes);
      const changed = Object.hasOwn(frameMap.outputs, file);
      if ((changed && frameMap.outputs[file] !== digest) || (!changed && !originals.has(file)))
        throw new Error("stale or missing output digest: " + file);
      if (originals.has(file)) {
        if (
          changed !== Object.hasOwn(frameMap.sources, file) ||
          (changed && !/^[a-f0-9]{64}$/.test(frameMap.sources[file]))
        )
          throw new Error("inconsistent frame map: " + file);
        sources.set(file, changed ? frameMap.sources[file] : digest);
      }
    }
    if (originals.has(file) && input) {
      const original = sha256(readFileSync(path.join(input, file)));
      if (frameMap && sources.get(file) !== original) throw new Error("stale input: " + file);
      sources.set(file, original);
    }
    const lines = text.split(/\r\n|[\n\r\u2028\u2029]/u);
    sizes.set(file, { bytes: bytes.length, lines: lines.length - Number(lines.at(-1) === "") });
    for (const dependency of dependencies(out, file, text, modules)) importers.get(dependency).push(file);
  }
  return { entry, sources, units, sizes, next: pathsToRoots(importers, [entry, ...vendors]) };
}

function distribution(sizes) {
  const summary = (key) => {
    const values = sizes.map((s) => s[key]).sort((a, b) => a - b);
    const percentile = (p) => values[Math.ceil(p * values.length) - 1];
    return { min: values[0], p50: percentile(0.5), p90: percentile(0.9), max: values.at(-1) };
  };
  return {
    count: sizes.length,
    totalBytes: sizes.reduce((n, s) => n + s.bytes, 0),
    bytes: summary("bytes"),
    lines: summary("lines"),
  };
}

export function compare(before, after, vendors = []) {
  const a = publication(before, vendors);
  const b = publication(after, vendors);
  if (a.entry !== b.entry || a.sources.size !== b.sources.size) throw new Error("different input graphs");
  for (const [source, digest] of a.sources) {
    if (b.sources.get(source) !== digest) throw new Error("different input: " + source);
  }

  const ownerChanges = [];
  const lostClaims = [];
  for (const source of a.sources.keys()) {
    const left = a.units.get(source) ?? new Map();
    const right = b.units.get(source) ?? new Map();
    for (const unit of [...new Set([...left.keys(), ...right.keys()])].sort((x, y) => x - y)) {
      const from = left.get(unit);
      const to = right.get(unit);
      const change = { source, unit, before: from?.placement ?? null, after: to?.placement ?? null };
      if (
        from?.placement.target !== to?.placement.target ||
        from?.placement.owner !== to?.placement.owner ||
        from?.placement.chunk !== to?.placement.chunk
      )
        ownerChanges.push(change);
      if (from?.claims) {
        const bindings = from.claims.filter((binding) => !to?.claims?.includes(binding));
        if (!to?.claims || bindings.length) lostClaims.push({ ...change, bindings });
      }
    }
  }

  const isolationRegressions = [];
  const files = [];
  for (const file of [...new Set([...a.sizes.keys(), ...b.sizes.keys()])].sort()) {
    files.push({ file, before: a.sizes.get(file) ?? null, after: b.sizes.get(file) ?? null });
    if (a.sizes.has(file) && !a.next.has(file) && b.next.has(file)) {
      const chain = [];
      for (let step = file; step !== null; step = b.next.get(step)) chain.push(step);
      isolationRegressions.push(chain);
    }
  }
  return {
    ownerChanges,
    lostClaims,
    isolationRegressions,
    sizes: { before: distribution([...a.sizes.values()]), after: distribution([...b.sizes.values()]) },
    files,
  };
}

const usage =
  "compare BEFORE.json BEFORE_OUT AFTER.json AFTER_OUT [--vendor FILE]... [--before-input DIR] [--after-input DIR]";

function main() {
  const { values, positionals } = parseArgs({
    allowPositionals: true,
    options: {
      vendor: { type: "string", multiple: true },
      "before-input": { type: "string" },
      "after-input": { type: "string" },
      help: { type: "boolean" },
    },
  });
  if (values.help) return console.log(usage);
  if (positionals.length !== 4) throw new Error(usage);
  if (process.env.BUILD_WORKING_DIRECTORY) process.chdir(process.env.BUILD_WORKING_DIRECTORY);
  const [left, before, right, after] = positionals;
  const load = (report, out, input) => ({ verdict: JSON.parse(readFileSync(report, "utf8")), out, input });
  const result = compare(
    load(left, before, values["before-input"]),
    load(right, after, values["after-input"]),
    values.vendor
  );
  console.log(JSON.stringify(result, null, 2));
}

if (import.meta.main) {
  try {
    main();
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
