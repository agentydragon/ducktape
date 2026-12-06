import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";

const observation = JSON.parse(readFileSync(process.env.CANVAS_IMAGE_BROWSER_OBSERVATION, "utf8"));
const { original, split } = observation;
for (const startup of [original, split]) {
  assert.deepEqual(startup.contexts, [{ canvas: 0, kind: "2d", filter: true }]);
}
assert.deepEqual(split.contexts, original.contexts);
assert.deepEqual(split.imageSources, original.imageSources);
const sources = original.imageSources;
assert.equal(sources.length, 4);
assert.equal(new Set(sources).size, sources.length);
assert(sources.every((source) => typeof source === "string" && source.startsWith("data:image/svg+xml,")));
assert(
  sources.every((source) => !/[\r\n]/.test(source)),
  "source values must fit the line protocol"
);

const output = execFileSync(process.env.CANVAS_IMAGE_STARTUP_TEST, sources, { encoding: "utf8" });
const lines = output.trimEnd().split("\n");
const effectsAt = lines.indexOf("--host-effects--");
const sourcesAt = lines.indexOf("--image-sources--");
assert(effectsAt > 0 && sourcesAt > effectsAt);

assert.deepEqual(lines.slice(0, effectsAt), [
  "dom.canvas.0",
  "dom.context2d.0",
  "true",
  "dom.img.0",
  "dom.img.1",
  "dom.img.2",
  "dom.img.3",
]);
assert.deepEqual(lines.slice(effectsAt + 1, sourcesAt), [
  "createElement:canvas",
  "getContext:2d",
  "createElement:img",
  "set:dom.img.0:src",
  "createElement:img",
  "set:dom.img.1:src",
  "createElement:img",
  "set:dom.img.2:src",
  "createElement:img",
  "set:dom.img.3:src",
]);
assert.deepEqual(lines.slice(sourcesAt + 1), sources);
