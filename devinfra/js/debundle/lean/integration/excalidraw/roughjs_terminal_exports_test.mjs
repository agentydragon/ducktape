import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";

const entry = "chunk-X4ON7R5K.js";
const bundle = process.env.EXCALIDRAW_OUTPUTS.split(" ").find((file) => file.endsWith("/bundle"));
assert(bundle);
const source = path.join(bundle, entry);
const bytes = readFileSync(source);
assert.equal(
  createHash("sha256").update(bytes).digest("hex"),
  "385d6b35fb88d57a77c6e3b6e85fbf21cd308fc75ce139da2cf0103f414cba92"
);

// Move an independent class ahead of two subclasses in the complete chunk.
const request = path.join(process.env.TEST_TMPDIR, "move.json");
const out = path.join(process.env.TEST_TMPDIR, "split");
const target = "prefix.mjs";
writeFileSync(request, JSON.stringify([{ source: entry, target, units: [0, 1, 2, 3, 4, 5, 6, 7, 10] }]));
const run = spawnSync(process.env.OPERATIONS, ["--placement-only", source, request, out], { encoding: "utf8" });
assert.ifError(run.error);
assert.equal(run.status, 0, run.stdout + run.stderr);
const verdict = JSON.parse(run.stdout);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.guarantee, "up-to-stop");
assert.equal(verdict.reference.end, "normal");
assert.deepEqual(verdict.modules.toSorted(), [entry, target]);

const wrapper = "vendor/roughjs.js";
async function loadGraph(root, viaWrapper) {
  const context = vm.createContext({});
  const effects = [];
  // Use a stateful supplied random function to observe the order of actual public calls.
  context.recordRandom = () => {
    effects.push(["random"]);
    return 0.125;
  };
  vm.runInContext("Math.random = recordRandom", context);
  const modules = new Map();
  function module(route) {
    if (modules.has(route)) return modules.get(route);
    assert(!route.startsWith("../") && !path.isAbsolute(route));
    const file = path.join(root, route);
    const m = new vm.SourceTextModule(readFileSync(file, "utf8"), { context, identifier: route });
    modules.set(route, m);
    return m;
  }
  const rootModule = module(viaWrapper ? wrapper : entry);
  await rootModule.link((request, parent) => {
    assert(request.startsWith("./") || request.startsWith("../"), request);
    return module(path.posix.normalize(path.posix.join(path.posix.dirname(parent.identifier), request)));
  });
  await rootModule.evaluate();
  const publicModule = modules.get(entry).namespace;
  assert.deepEqual(Object.keys(publicModule), ["a", "b", "c"]);
  if (viaWrapper) {
    assert.deepEqual(Object.keys(rootModule.namespace), ["default"]);
    assert.equal(rootModule.namespace.default, publicModule.c);
  }
  assert.deepEqual(effects, [], "evaluation must not draw or consume random values");
  return { publicModule, effects, routes: [...modules.keys()].sort() };
}

async function observe(root, viaWrapper = false) {
  const { publicModule: api, effects, routes } = await loadGraph(root, viaWrapper);
  const random = new api.a(123);
  assert.equal(random.constructor, api.a);
  const gen = api.c.generator({ options: { seed: 123 } });
  assert.equal(gen.constructor, api.b);
  assert.equal(Object.getPrototypeOf(gen), api.b.prototype);
  const drawOptions = { seed: 123, fill: "#090", fillStyle: "zigzag" };
  const rectangle = gen.rectangle(1, 2, 13, 17, drawOptions);
  assert.equal(Object.getPrototypeOf(rectangle.options.randomizer), api.a.prototype);
  assert(rectangle.sets.some(({ type }) => type === "fillSketch"));
  const methods = [
    "save",
    "restore",
    "beginPath",
    "moveTo",
    "lineTo",
    "bezierCurveTo",
    "stroke",
    "fill",
    "setLineDash",
  ];
  const canvas = {
    getContext(kind) {
      effects.push(["getContext", kind]);
      return Object.fromEntries(methods.map((method) => [method, (...args) => effects.push([method, ...args])]));
    },
  };
  const drawing = api.c.canvas(canvas);
  assert.equal(drawing.generator.constructor, api.b);
  drawing.line(1, 2, 3, 4, { seed: 123 });
  const next = random.next();
  const seed = api.c.newSeed();
  assert(effects.some(([kind]) => kind === "stroke"));
  assert.equal(effects.at(-1)[0], "random");
  return {
    routes,
    values: JSON.parse(JSON.stringify({ rectangle, next, seed })),
    effects,
    publicFunctions: [api.a, api.b, api.c.generator, api.c.canvas, api.c.newSeed].map((fn) => [
      fn.name,
      Function.prototype.toString.call(fn),
    ]),
  };
}

const direct = await observe(bundle);
const throughFacade = await observe(bundle, true);
const split = await observe(out);
assert.deepEqual(direct.routes, [entry]);
assert.deepEqual(split.routes, [entry, target]);
assert.deepEqual(split.values, direct.values);
assert.deepEqual(split.effects, direct.effects);
assert.deepEqual(throughFacade.routes, ["chunk-BLPUKQJE.js", entry, wrapper]);
assert.deepEqual(throughFacade.values, direct.values);
assert.deepEqual(throughFacade.effects, direct.effects);
assert.deepEqual(throughFacade.publicFunctions, direct.publicFunctions);
writeFileSync(
  path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "outcomes.json"),
  JSON.stringify({ direct, throughFacade, split }, null, 2)
);
