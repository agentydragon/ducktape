import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { test } from "node:test";

test("guarded arithmetic on linked batch attempts", () => {
  execFileSync(process.env.GUARDED_ARITHMETIC, [join(import.meta.dirname, "../../fixtures/cli/arithmetic_order")], {
    stdio: "inherit",
  });
});
