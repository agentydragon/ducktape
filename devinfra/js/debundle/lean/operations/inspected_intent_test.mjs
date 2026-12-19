import { execFileSync } from "node:child_process";
import { appendFileSync, cpSync, mkdtempSync } from "node:fs";
import path from "node:path";

const source = path.join(import.meta.dirname, "fixtures/cli/scalar_authored");
const explicit = mkdtempSync(path.join(process.env.TEST_TMPDIR, "explicit-"));
cpSync(source, explicit, { recursive: true, dereference: true });
appendFileSync(path.join(explicit, "modules/pair.yaml"), "\nimports: []\n");
execFileSync(process.env.INSPECT_INTENT, [source, explicit], { stdio: "inherit" });
