import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";

const deployment = {
  platform: "Linux x86_64",
  userAgent: "Pinned browser for the fixture",
  random: [
    { bits: "3fe0000000000000", radix36: "0.i" },
    { bits: "3fd0000000000000", radix36: "0.9" },
  ],
};
const directory = process.env.TEST_TMPDIR;
const deploymentFile = path.join(directory, "react-expando-deployment.json");
writeFileSync(deploymentFile, JSON.stringify(deployment));

function runModel(name, source) {
  const entry = path.join(directory, `${name}.mjs`);
  writeFileSync(entry, source);
  const modeled = JSON.parse(
    execFileSync(process.env.EDITOR_INIT_RUNNER, [entry, "http://127.0.0.1", deploymentFile], {
      encoding: "utf8",
    })
  );
  return { entry, modeled };
}

const source = `
  const containerKey = "__reactContainer$" + Math.random().toString(36).slice(2);
  const listeningKey = "_reactListening" + Math.random().toString(36).slice(2);
  const root = document.getElementById("root");
  if (root[containerKey] === undefined && root[listeningKey] === undefined &&
      document[listeningKey] === undefined) {
    window.addEventListener("absent", () => {});
  }
  const fiber = {tag: 3};
  root[containerKey] = fiber;
  root[listeningKey] = true;
  document[listeningKey] = true;
  window.addEventListener("present:" + (root[containerKey] === fiber) + ":" +
      root[listeningKey] + ":" + document[listeningKey], () => {});
`;
const { entry, modeled } = runModel("react-root-expando", source);
const native = JSON.parse(
  execFileSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      `import {pathToFileURL} from 'node:url';
       import {readFileSync} from 'node:fs';
       const {random} = JSON.parse(readFileSync(process.argv[2], 'utf8'));
       const bytes = new DataView(new ArrayBuffer(8));
       let index = 0;
       Math.random = () => {
         bytes.setBigUint64(0, BigInt('0x' + random[index++].bits));
         return bytes.getFloat64(0);
       };
       const registrations = [];
       globalThis.window = {addEventListener: type => registrations.push({target: 'window', type})};
       const root = {nodeType: 1};
       globalThis.document = {nodeType: 9, getElementById: name => name === 'root' ? root : null};
       root.ownerDocument = document;
       await import(pathToFileURL(process.argv[1]));
       console.log(JSON.stringify(registrations));`,
      entry,
      deploymentFile,
    ],
    { encoding: "utf8" }
  )
);
assert.deepEqual(native, [
  { target: "window", type: "absent" },
  { target: "window", type: "present:true:true:true" },
]);
assert.equal(modeled.end, "normal", JSON.stringify(modeled));
assert.deepEqual(modeled.registrations, native);
assert.equal(modeled.randomConsumed, 2);

const unrelated = runModel(
  "unrelated-root-expando",
  'document.getElementById("root")["__reactContainer$not-the-sample"];'
).modeled;
assert.equal(unrelated.end, "unknown", JSON.stringify(unrelated));
assert.match(unrelated.reason, /unsupported host reference root\.__reactContainer\$not-the-sample/);
