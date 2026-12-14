// Mutation test of the Lean checker: tamper with one thing in an accepted output, keep the certificate, and check that
// `translate` rejects it.
//
//   node mutate.mjs <bundle.json> <output.json> <cert.json> [--count N] [--seed S]
//
// Mutants: a literal changed, an operator changed, a reference re-pointed at another module-scope name, a local
// binder changed, a statement dropped from a block, two distinct call arguments swapped.
import { spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { seededRandom } from "../seeded_random.mjs";
import { checkerVerdict } from "./checker_verdict.mjs";
import { bodyUnits } from "./frontend.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const translate = process.env.TRANSLATE ?? path.join(here, "../.lake/build/bin/translate");
const comparisonJson = (value) =>
  JSON.stringify(value, function (key, field) {
    if (["start", "end"].includes(key)) return undefined;
    if (this?.type === "Literal" && ["value", "raw", "regex", "bigint"].includes(key)) return undefined;
    return field;
  });
function changeLiteral(old) {
  if (old.startsWith("s:")) return old + "!";
  if (old.startsWith("b:")) return old === "b:true" ? "b:false" : "b:true";
  return old === "n:0" ? "n:1" : "n:0";
}

// Record edits by site. Reference alternatives depend on the complete binder set,
// so enumerate them lazily after traversal, without building a Cartesian product.
function discover(output, random) {
  const sites = {
    literal: [],
    operator: [],
    topReference: [],
    localReference: [],
    dropStatement: [],
    swapArguments: [],
  };
  function replace(kind, node, key, value) {
    sites[kind].push([{ node, key, value }]);
  }
  function* redirect(node, key, names) {
    for (const value of random.shuffle(names)) if (value !== node[key]) yield { node, key, value };
  }
  function* drops(node) {
    for (const index of random.shuffle(node.body.keys()))
      yield { node, key: "body", value: node.body.toSpliced(index, 1) };
  }
  output.modules.forEach((module) => {
    const names = new Set();
    for (const unit of bodyUnits(module.program)) {
      const binders = new Set();
      const walk = (node, parent, key) => {
        if (Array.isArray(node)) {
          node.forEach((child, i) => walk(child, node, i));
          if (node.length > 0 && key === "body" && parent?.type === "BlockStatement")
            sites.dropStatement.push(drops(parent));
          return;
        }
        if (node === null || typeof node !== "object") return;
        if (node.type === "Literal" && /^[snb]:/.test(node.lit)) {
          replace("literal", node, "lit", changeLiteral(node.lit));
        } else if (node.type === "BinaryExpression" && ["+", "-", "*", "<", ">", "==="].includes(node.operator))
          replace("operator", node, "operator", node.operator === "+" ? "-" : "+");
        else if (node.type === "CallExpression" && node.arguments.length >= 2) {
          // One swap per call suffices. If a distinct pair exists, some argument differs from the first.
          const args = node.arguments;
          const first = comparisonJson(args[0]);
          const other = args.findIndex((arg, i) => i > 0 && comparisonJson(arg) !== first);
          if (other !== -1) {
            const swapped = [...args];
            [swapped[0], swapped[other]] = [args[other], args[0]];
            replace("swapArguments", node, "arguments", swapped);
          }
        }
        if (node.type === "Identifier" && node.k === "T") {
          names.add(node.name);
          if (node.d !== 1) sites.topReference.push(redirect(node, "name", names));
        }
        if (node.type === "Identifier" && node.k === "L") {
          binders.add(node.b);
          sites.localReference.push(redirect(node, "b", binders));
        }
        for (const [k, v] of Object.entries(node)) walk(v, node, k);
      };
      walk(unit, null, null);
    }
  });

  function* edits(pool) {
    for (const site of random.shuffle(pool)) yield* site;
  }
  return Object.fromEntries(Object.entries(sites).map(([kind, pool]) => [kind, edits(pool)]));
}

function* distinct(output, pools) {
  const seen = new Set([comparisonJson(output)]);
  const active = new Map(Object.entries(pools));
  // Round robin without replacement. Empty sites and duplicates never consume a check.
  while (active.size) {
    for (const [kind, pool] of active) {
      let next;
      while (!(next = pool.next()).done) {
        const { node, key, value } = next.value;
        const old = node[key];
        node[key] = value;
        const signature = comparisonJson(output);
        const json = seen.has(signature) ? null : JSON.stringify(output);
        node[key] = old;
        if (json === null) continue;
        seen.add(signature);
        yield { kind, json };
        break;
      }
      if (next.done) active.delete(kind);
    }
  }
}

export function checkMutations(bundlePath, outputPath, certPath, { count = 12, seed = 1, find = discover } = {}) {
  const check = (file) =>
    checkerVerdict(spawnSync(translate, [bundlePath, file, certPath], { encoding: "utf8", maxBuffer: 1 << 28 }));
  if (check(outputPath) !== "accept") throw new Error("mutation control was not accepted");
  const output = JSON.parse(readFileSync(outputPath, "utf8"));
  const pools = find(output, seededRandom(seed));
  const rejected = Object.fromEntries(Object.keys(pools).map((kind) => [kind, 0]));
  if (!Number.isSafeInteger(count) || count <= 0) throw new Error("expected positive integer --count");
  const work = mkdtempSync(path.join(process.env.TEST_TMPDIR ?? tmpdir(), "mutate_"));
  let total = 0;
  for (const { kind, json } of distinct(output, pools)) {
    // The first round covers every applicable kind. Do not report partial coverage as success.
    if (total === count) {
      if (!rejected[kind]) throw new Error(`--count ${count} misses applicable kind ${kind}`);
      break;
    }
    const file = path.join(work, `${kind}.json`);
    writeFileSync(file, json);
    const verdict = check(file);
    if (verdict !== "reject") throw new Error(`SURVIVED ${kind}: ${verdict} (${file}, seed ${seed})`);
    rejected[kind]++;
    total++;
  }
  if (!total) throw new Error("no distinct mutants");
  rmSync(work, { recursive: true, force: true });
  return { seed, total, rejected };
}

if (import.meta.main) {
  const [bundlePath, outputPath, certPath, ...rest] = process.argv.slice(2);
  const option = (name) => (rest.includes(`--${name}`) ? Number(rest[rest.indexOf(`--${name}`) + 1]) : undefined);
  console.log(
    JSON.stringify(checkMutations(bundlePath, outputPath, certPath, { count: option("count"), seed: option("seed") }))
  );
}
