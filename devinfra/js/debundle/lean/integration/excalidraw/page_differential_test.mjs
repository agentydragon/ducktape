import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";

function run(name, source) {
  const input = path.join(process.env.TEST_TMPDIR, `${name}.mjs`);
  writeFileSync(input, source);
  const modeled = JSON.parse(execFileSync(process.env.EDITOR_INIT_RUNNER, [input], { encoding: "utf8" }));
  const native = JSON.parse(
    execFileSync(
      process.execPath,
      [
        "--input-type=module",
        "-e",
        `import {pathToFileURL} from 'node:url';
        const registrations = [];
        globalThis.window = {addEventListener: (type) => registrations.push({target: 'window', type})};
        await import(pathToFileURL(process.argv[1]));
        console.log(JSON.stringify(registrations));`,
        input,
      ],
      { encoding: "utf8" }
    )
  );
  return { modeled, native };
}

const prototype = run(
  "object-prototype",
  `
  if (Object.getPrototypeOf({}) !== Object.prototype) throw "incorrect Object.prototype identity";
  window.addEventListener("same prototype", () => {});
`
);
assert.equal(prototype.modeled.end, "normal", JSON.stringify(prototype.modeled));
assert.deepEqual(prototype.modeled.registrations, prototype.native);

const apply = run(
  "apply-arraylike",
  `
  let calls = "";
  const args = {get length() { calls += "L"; return 2; }, get 0() { calls += "0"; return 65; },
    get 1() { calls += "1"; return 0x10042; }};
  const text = String.fromCharCode.apply(null, args);
  if (calls !== "L01" || text !== "AB") throw "array-like apply failed";
  window.addEventListener(text, () => {});
`
);
assert.equal(apply.modeled.end, "normal", JSON.stringify(apply.modeled));
assert.deepEqual(apply.modeled.registrations, apply.native);

const alias = run(
  "aliased",
  `
  const input = [-1.9, 2147483648, 4294967297, NaN, Infinity];
  const crc = new Int32Array(input);
  input[0] = 42;
  window.addEventListener(
    "copy:" + crc[0] + ":" + crc[1] + ":" + crc[2] + ":" + crc[3] + ":" + crc[4], () => {});

  const bytes = new Uint8Array(4);
  const signed = new Int32Array(bytes.buffer);
  const unsigned = new Uint32Array(bytes.buffer);
  window.addEventListener(
    "start:" + signed[0] + ":" + bytes.length + ":" + signed.byteLength + ":" + bytes.buffer.byteLength + ":" +
    unsigned.byteOffset, () => {});
  bytes[0] = 258.9;
  bytes[3] = -1.2;
  window.addEventListener("bytes:" + bytes[0] + ":" + bytes[3] + ":" + signed[0] + ":" + unsigned[0], () => {});
  signed[0] = -4294967298.7;
  window.addEventListener("signed:" + signed[0] + ":" + unsigned[0] + ":" + bytes[0] + ":" + bytes[3], () => {});
  unsigned[0] = 4294967299.8;
  window.addEventListener("unsigned:" + signed[0] + ":" + unsigned[0] + ":" + bytes[0] + ":" + bytes[3], () => {});
  bytes[0] = "257";
  bytes[1] = true;
  bytes[2] = undefined;
  bytes[4] = 9;
  window.addEventListener("coercion:" + bytes[0] + ":" + bytes[1] + ":" + bytes[2] + ":" + bytes[4], () => {});

  const words = new Uint16Array(bytes.buffer);
  window.addEventListener("words:" + words.length + ":" + words[0] + ":" + words[1], () => {});
  words[1] = 66051.9;
  const table = new Uint16Array([258, 24577, 65537.9, -1.2]);
  window.addEventListener(
    "word write:" + words[1] + ":" + bytes[2] + ":" + bytes[3] + ":" + unsigned[0] +
    ":" + table[0] + ":" + table[1] + ":" + table[2] + ":" + table[3], () => {});
`
);
assert.equal(alias.modeled.end, "normal", JSON.stringify(alias.modeled));
assert.equal(alias.native.length, 8);
assert.deepEqual(alias.modeled.registrations, alias.native);

const custom = run(
  "custom-iterator",
  `
  const input = [1, 2];
  input[Symbol.iterator] = () => ({next: () => ({done: true})});
  const array = new Int32Array(input);
  window.addEventListener("custom:" + array.length, () => {});
`
);
assert.deepEqual(custom.native, [{ target: "window", type: "custom:0" }]);
assert.equal(custom.modeled.end, "unknown", JSON.stringify(custom.modeled));
assert.match(custom.modeled.reason, /intrinsic Array iterator/);
