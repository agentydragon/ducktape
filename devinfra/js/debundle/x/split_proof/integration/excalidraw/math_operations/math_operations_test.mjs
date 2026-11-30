import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";
import { parse } from "acorn";
import { build, version } from "esbuild";

const upstreamEntry = "packages/math/index.ts";
const outputEntry = "packages/math/index.mjs";

function stage(root, src, name) {
  const target = path.join(root, name);
  mkdirSync(path.dirname(target), { recursive: true });
  copyFileSync(src, target);
  return target;
}

async function flatten(root) {
  assert.equal(version, "0.28.2");
  const upstream = path.join(root, "excalidraw-0.18.1");
  for (const src of process.env.EXCALIDRAW_MATH_SOURCES.split(" ")) {
    const name = src.match(/(?:^|\/)(packages\/.+|tsconfig\.json)$/)?.[1];
    assert.ok(name, src);
    stage(upstream, src, name);
  }

  const promisePool = stage(root, process.env.PROMISE_POOL, "external/es6-promise-pool/es6-promise-pool.js");
  const openColor = stage(root, process.env.OPEN_COLOR, "external/open-color/open-color.json");
  return build({
    absWorkingDir: upstream,
    entryPoints: [upstreamEntry],
    bundle: true,
    format: "esm",
    platform: "neutral",
    target: "es2022",
    metafile: true,
    write: false,
    plugins: [
      {
        name: "pinned-upstream-dependencies",
        setup(builder) {
          builder.onResolve({ filter: /^es6-promise-pool$/ }, () => ({ path: promisePool }));
          builder.onResolve({ filter: /^open-color$/ }, () => ({ path: openColor }));
        },
      },
    ],
  });
}

function parseModule(source, onComment) {
  return parse(source, { sourceType: "module", ecmaVersion: 2022, onComment }).body;
}

function withoutLocations(nodes) {
  return JSON.parse(JSON.stringify(nodes, (key, value) => (["start", "end", "raw"].includes(key) ? undefined : value)));
}

function checkPlacement(source, inputs, out, verdict) {
  const markers = [];
  const body = parseModule(source, (block, text, _start, end) => {
    const file = text.trim();
    if (!block && Object.hasOwn(inputs, file)) markers.push({ file, end });
  });
  const contributingInputs = Object.keys(inputs).filter((name) => inputs[name].bytesInOutput > 0);
  assert.deepEqual(
    Object.keys(inputs).filter((name) => inputs[name].bytesInOutput === 0),
    [upstreamEntry]
  );
  assert.deepEqual([...new Set(markers.map(({ file }) => file))].sort(), contributingInputs.sort());
  assert.equal(contributingInputs.filter((name) => name.startsWith("packages/math/")).length, 11);
  assert.equal(body.length, 123);

  // esbuild's source comments mark the implementation blocks. The generated
  // PromisePool bridge occurs under the first editor utils marker, before
  // open-color and editor constants. Keep it separate to preserve initialization order.
  const expected = new Map();
  for (const stmt of body) {
    const input = markers.findLast(({ end }) => end < stmt.start)?.file;
    let owner = "prelude.mjs";
    if (stmt.type === "ExportNamedDeclaration") owner = outputEntry;
    else if (stmt.declarations?.[0].id.name === "import_es6_promise_pool") owner = "pool-interop.mjs";
    else if (input) owner = input.replace(/^\.\.\/external\//, "vendor/").replace(/\.(?:ts|js|json)$/, ".mjs");
    if (!expected.has(owner)) expected.set(owner, []);
    expected.get(owner).push(stmt);
  }

  const files = readdirSync(out, { recursive: true, withFileTypes: true })
    .filter((entry) => !entry.isDirectory())
    .map((entry) => path.relative(out, path.join(entry.parentPath, entry.name)))
    .sort();
  assert.deepEqual(files, [...expected.keys()].sort());
  assert.deepEqual(verdict.modules.toSorted(), files);
  for (const [file, original] of expected) {
    const emitted = parseModule(readFileSync(path.join(out, file), "utf8")).filter(
      (stmt) =>
        stmt.type !== "ImportDeclaration" &&
        (file === outputEntry || stmt.type !== "ExportNamedDeclaration" || stmt.declaration)
    );
    assert.deepEqual(withoutLocations(emitted), withoutLocations(original), file);
  }
}

function observe(api, exports) {
  assert.deepEqual(Object.keys(api), exports);
  const start = api.pointFrom(0, 0);
  const end = api.pointFrom(4, 4);
  const cross = api.lineSegment(api.pointFrom(-1, 2), api.pointFrom(5, 2));
  const diagonal = api.lineSegment(start, end);
  const box = api.rectangle(start, end);
  const polygon = api.polygon(start, [4, 0], end, [0, 4]);
  const curve = api.curve(start, [1, 1], [3, 3], end);
  const rangePair = [2, 4];
  const range = api.rangeInclusiveFromPair(rangePair);
  assert.equal(range, rangePair);
  assert.deepEqual(api.linesIntersectAt(api.line(...cross), api.line(...diagonal)), [2, 2]);
  assert.deepEqual(api.segmentsIntersectAt(cross, diagonal), [2, 2]);
  assert.deepEqual(api.rangeIntersection(range, api.rangeInclusive(4, 6)), [4, 4]);
  assert.equal(api.rangeIntersection(range, api.rangeInclusive(5, 6)), null);
  assert.ok(api.polygonIncludesPoint([2, 2], polygon));
  assert.ok(api.pointOnPolygon([0, 2], polygon));

  return {
    angle: [api.cartesian2Polar([0, -2]), api.isRightAngleRads(Math.PI / 2)],
    curve: [api.isCurve(curve), api.curveClosestPoint(curve, [2, 2]), api.curveIntersectLineSegment(curve, cross)],
    line: api.linesIntersectAt(api.line(start, [1, 1]), api.line([1, 0], [2, 1])),
    point: [api.pointRotateDegs(end, start, 90), api.pointsEqual([4.00001, 4], end)],
    polygon,
    range: [api.rangeIncludesValue(2, range), api.rangesOverlap(range, api.rangeInclusive(5, 7))],
    rectangle: api.rectangleIntersectLineSegment(box, cross),
    segment: [api.distanceToLineSegment([2, 0], cross), api.segmentsIntersectAt(cross, api.lineSegment(start, [1, 0]))],
    triangle: [
      api.triangleIncludesPoint([start, [4, 0], end], [2, 1]),
      api.triangleIncludesPoint([start, [4, 0], end], [1, 2]),
    ],
    utils: [api.clamp(8, 2, 4), api.roundToStep(7, 5), api.isCloseTo(1, 1.00001)],
    vector: [api.vectorNormalize([3, 4]), api.vectorCross([1, 2], [3, 4])],
  };
}

test("recover the complete Excalidraw v0.18.1 math entry and all contributing source files", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "excalidraw-math-"));
  const bundleStart = performance.now();
  const { outputFiles, metafile } = await flatten(root);
  const bundleMs = performance.now() - bundleStart;
  const [file] = outputFiles;
  const [artifact] = Object.values(metafile.outputs);
  assert.equal(outputFiles.length, 1);
  assert.deepEqual(artifact.imports, []);
  assert.equal(artifact.exports.length, 63);
  // Operations use exact bundle ordinals. Review their ownership on any change to the input.
  assert.equal(
    createHash("sha256").update(file.text).digest("hex"),
    "23f169a9ba99a378bbb5f992f0d8667a42e61594c1d8620392771ac9443fd187"
  );
  const entry = path.join(root, "entry.mjs");
  writeFileSync(entry, file.text);
  const out = path.join(root, "split");
  const operations = fileURLToPath(new URL("operations.json", import.meta.url));
  const replayStart = performance.now();
  const replay = spawnSync(process.env.OPERATIONS, [entry, operations, out], { encoding: "utf8" });
  const replayMs = performance.now() - replayStart;
  assert.ifError(replay.error);
  assert.equal(replay.status, 0, replay.stdout + replay.stderr);
  const verdict = JSON.parse(replay.stdout);
  assert.equal(verdict.status, "accepted");
  checkPlacement(file.text, artifact.inputs, out, verdict);

  // Editor constants read the browser location once at startup through the math range import.
  const startup = [];
  Object.defineProperty(globalThis, "navigator", { value: { platform: "Linux", userAgent: "" }, configurable: true });
  globalThis.window = {
    get location() {
      startup.push("window.location");
      return { origin: "https://example.test" };
    },
  };
  const exports = artifact.exports.toSorted();
  const original = observe(await import(pathToFileURL(entry)), exports);
  assert.deepEqual(startup.splice(0), ["window.location"]);
  assert.deepEqual(observe(await import(pathToFileURL(path.join(out, outputEntry))), exports), original);
  assert.deepEqual(startup, ["window.location"]);

  console.log(JSON.stringify({ bytes: file.contents.length, modules: verdict.modules.length, bundleMs, replayMs }));
});
