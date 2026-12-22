import { execFileSync } from "node:child_process";
import path from "node:path";
import { test } from "node:test";

test("transfer all replies on the installed denial split from one checked schedule", () => {
  execFileSync(process.env.MACHINE_FAMILY, [path.join(import.meta.dirname, "../../fixtures/d1_denial/entry.mjs")], {
    stdio: "inherit",
  });
});
