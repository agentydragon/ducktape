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

function assertNormalObservations({ modeled, native }, types) {
  assert.deepEqual(
    native,
    types.map((type) => ({ target: "window", type }))
  );
  assert.equal(modeled.end, "normal", JSON.stringify(modeled));
  assert.deepEqual(modeled.registrations, native);
}

const control = run(
  "module-try",
  `
  let summary = "";
  try { summary += "A"; throw "B"; } catch (caught) { summary += caught; } finally { summary += "C"; }
  for (let i = 0; i < 2; i++) summary += i;
  if (summary === "ABC01") { window.addEventListener(summary, () => {}); }
`
);
assert.deepEqual(control.native, [{ target: "window", type: "ABC01" }]);
assert.equal(control.modeled.end, "normal", JSON.stringify(control.modeled));
assert.deepEqual(control.modeled.registrations, control.native);

const text = run(
  "browser-detection",
  String.raw`
  const result = [/Mac|iPod|iPhone|iPad/.test("Linux x86_64"), /^Win/.test("Windows"),
    /^Win/.test("DarWin"), /\b(android)\b/i.test("x Android!"), /\b(android)\b/i.test("androids"),
    "Device Mac".includes("Mac"), "v rv:".indexOf("rv:"), "🧪X".indexOf("X"), "Alpha".startsWith("al")];
  window.addEventListener("" + result[0] + result[1] + result[2] + result[3] + result[4]
    + result[5] + result[6] + result[7] + result[8], () => {});
`
);
assert.deepEqual(text.native, [{ target: "window", type: "falsetruefalsetruefalsetrue22false" }]);
assert.equal(text.modeled.end, "normal", JSON.stringify(text.modeled));
assert.deepEqual(text.modeled.registrations, text.native);

const prototype = run(
  "object-prototype",
  `
  const observed = Object.getPrototypeOf({}) === Object.prototype;
  window.addEventListener("same prototype:" + observed, () => {});
`
);
assertNormalObservations(prototype, ["same prototype:true"]);

const apply = run(
  "apply-arraylike",
  `
  let calls = "";
  const args = {
    get length() { calls = calls + "L"; return 2; },
    get 0() { calls = calls + "0"; return 65; },
    get 1() { calls = calls + "1"; return 0x10042; },
  };
  const text = String.fromCharCode.apply(null, args);
  window.addEventListener(calls + ":" + text, () => {});
`
);
assertNormalObservations(apply, ["L01:AB"]);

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
  const words = new Uint16Array(bytes.buffer);
  window.addEventListener("words:" + words.length + ":" + words[0] + ":" + words[1], () => {});
  signed[0] = -4294967298.7;
  window.addEventListener("signed:" + signed[0] + ":" + unsigned[0] + ":" + bytes[0] + ":" + bytes[3], () => {});
  unsigned[0] = 4294967299.8;
  window.addEventListener("unsigned:" + signed[0] + ":" + unsigned[0] + ":" + bytes[0] + ":" + bytes[3], () => {});
  bytes[0] = "257";
  bytes[1] = true;
  bytes[2] = undefined;
  bytes[4] = 9;
  window.addEventListener("coercion:" + bytes[0] + ":" + bytes[1] + ":" + bytes[2] + ":" + bytes[4], () => {});

  words[1] = 66051.9;
  const table = new Uint16Array([258, 24577, 65537.9, -1.2]);
  window.addEventListener(
    "word write:" + words[1] + ":" + bytes[2] + ":" + bytes[3] + ":" + unsigned[0] +
    ":" + table[0] + ":" + table[1] + ":" + table[2] + ":" + table[3], () => {});
`
);
assertNormalObservations(alias, [
  "copy:-1:-2147483648:1:0:0",
  "start:0:4:4:4:0",
  "bytes:2:255:-16777214:4278190082",
  "words:2:2:65280",
  "signed:-2:4294967294:254:255",
  "unsigned:3:3:3:0",
  "coercion:1:1:0:undefined",
  "word write:515:3:2:33751297:258:24577:1:65535",
]);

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
