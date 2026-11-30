// Replay upstream-file recovery on the full package entries.
import assert from "node:assert/strict";
import { mkdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { replay } from "./replay.mjs";
import { replaySemver } from "./semver.mjs";

const [output] = process.argv.slice(2);
if (!output || !path.isAbsolute(output)) throw new Error("supply a fresh absolute output directory");
mkdirSync(output);

const parser = readFileSync(fileURLToPath(import.meta.resolve("acorn")), "utf8");
const acorn = await replay(
  output,
  "acorn",
  parser,
  "76254fc76529713b4dfd2532972d17a991ffd9aafeebb1f977445b5506b9fb0b",
  (api) => {
    // U+1D7CE is valid in the continuation of an identifier.
    const binding = api.parse("let a𝟎 = 1", { ecmaVersion: 2022 }).body[0].declarations[0].id.name;
    assert.equal(binding, "a𝟎");
    return Object.keys(api);
  }
);

console.log("acorn", acorn.verdict);

const semver = await replaySemver(output);
console.log("semver", semver.verdict);
if ([acorn, semver].some(({ verdict }) => verdict.status === "rejected")) process.exitCode = 1;
