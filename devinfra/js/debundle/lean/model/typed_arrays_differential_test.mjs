import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const native = Array.from(
  vm.runInNewContext(`
    const input = [-1.9, 2147483648, 4294967297, NaN, Infinity];
    const crc = new Int32Array(input);
    input[0] = 42;
    const copy = "copy:" + [crc[0], crc[1], crc[2], crc[3], crc[4]].join(":");

    const constructors = [Uint8Array, Uint16Array, Int32Array, Uint32Array];
    const types = constructors.map((C) => {
      const view = new C(2);
      return "type:" + C.name + ":" + view.length + ":" + view.byteLength + ":" +
        view.byteOffset + ":" + view[0];
    });

    const bytes = new Uint8Array(8);
    const signed = new Int32Array(bytes.buffer);
    const unsigned = new Uint32Array(bytes.buffer);
    const words = new Uint16Array(bytes.buffer);
    const offsetView = new Uint16Array(bytes.buffer, 2, 2);
    const start = "start:" + signed[0] + ":" + bytes.byteLength + ":" +
      bytes.buffer.byteLength + ":" + unsigned.byteOffset + ":" + signed.length;
    const offset = "offset:" + offsetView.byteOffset + ":" + offsetView.byteLength + ":" +
      offsetView.length + ":" + words.byteOffset;

    bytes[0] = 258.9;
    bytes[3] = -1.2;
    const byteLine = "bytes:" + bytes[0] + ":" + bytes[3] + ":" + signed[0] + ":" + unsigned[0];
    signed[0] = -4294967298.7;
    const signedLine = "signed:" + signed[0] + ":" + unsigned[0] + ":" + bytes[0] + ":" + bytes[3];
    unsigned[1] = 4294967299.8;
    const unsignedLine = "unsigned:" + signed[1] + ":" + unsigned[1] + ":" + bytes[4] + ":" + bytes[7];
    words[1] = 66051.9;
    const wordsLine = "words:" + words[1] + ":" + bytes[2] + ":" + bytes[3] + ":" + unsigned[0];
    offsetView[0] = 4660;
    const offsetWrite = "offset-write:" + offsetView[0] + ":" + bytes[2] + ":" + bytes[3] + ":" + signed[0];

    bytes[0] = "257";
    bytes[1] = true;
    bytes[2] = undefined;
    bytes[8] = 9;
    const coercion = "coercion:" + bytes[0] + ":" + bytes[1] + ":" + bytes[2] + ":" + bytes[8];
    const before = String(bytes[8]);
    bytes[8] = 42;
    const after = String(bytes[8]);

    const rangeError = (f) => {
      try { f(); return false; }
      catch (error) { return error instanceof RangeError; }
    };
    const badBounds = rangeError(() => new Int32Array(bytes.buffer, 4, 2));
    const badAlignment = rangeError(() => new Uint16Array(bytes.buffer, 1));
    const pastEnd = rangeError(() => new Uint32Array(bytes.buffer, 9));
    const bounds = "bounds:" + before + ":" + after + ":" + badBounds + ":" + badAlignment + ":" + pastEnd;
    const unsupported = "unsupported:true:true:true";
    [copy, ...types, start, offset, byteLine, signedLine, unsignedLine, wordsLine,
      offsetWrite, coercion, bounds, unsupported];
  `)
).map(String);
const model = execFileSync(process.env.TYPED_ARRAYS_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, native);
