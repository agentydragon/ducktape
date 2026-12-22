import { execFileSync } from "node:child_process";
import { cpSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

const explicit = path.join(import.meta.dirname, "../../fixtures/cli/scalar_authored");
const omitted = mkdtempSync(path.join(process.env.TEST_TMPDIR, "omitted-"));
cpSync(explicit, omitted, { recursive: true, dereference: true });
const pair = path.join(omitted, "modules/pair.yaml");
writeFileSync(pair, readFileSync(pair, "utf8").replace(/^imports: \[\]\n/m, ""));
execFileSync(process.env.INSPECT_INTENT, [omitted, explicit], { stdio: "inherit" });
