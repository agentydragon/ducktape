import { strict as assert } from "node:assert";
import { createHash } from "node:crypto";
import { readdirSync, readFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import path from "node:path";
import { fileURLToPath } from "node:url";
import * as acorn from "acorn";
import * as eslintScope from "eslint-scope";
import { dumpParsed } from "../../frontend/annotated_estree.mjs";
import { parseModule } from "../../frontend/scope_metadata.mjs";

const root = process.env.TEST_TMPDIR;
assert(root, "TEST_TMPDIR is required");
const output = path.join(root, "library-split-dumps");
const prepare = fileURLToPath(new URL("./prepare.mjs", import.meta.url));
const result = spawnSync(process.execPath, [prepare, output, "acorn", "semver"], {
  encoding: "utf8",
  timeout: 120_000,
});
assert.equal(result.status, 0, `${result.stdout}\n${result.stderr}`);
assert.deepEqual(readdirSync(output).sort(), ["acorn.mjs", "semver.mjs"]);

// These pins cover the independent Acorn/ESLint reference encoding.
const hashes = {};
for (const name of ["acorn", "semver"]) {
  const source = readFileSync(path.join(output, `${name}.mjs`), "utf8");
  const dump = dumpParsed(parseModule(source, acorn.parse, eslintScope));
  hashes[name] = createHash("sha256").update(JSON.stringify(dump)).digest("hex");
}
assert.deepEqual(hashes, {
  acorn: "1919f5638c7363c75ef59df0e73500b257255f0fb3eea11e973e78449c9f0da9",
  semver: "6c9033692ceea2e55dad97e1d3593c923e0f227d78adf84ee83dbba302956ff4",
});
console.log(JSON.stringify(hashes));
