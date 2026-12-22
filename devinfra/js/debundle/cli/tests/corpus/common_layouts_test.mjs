import { execFileSync } from "node:child_process";
import { join } from "node:path";

const root = join(import.meta.dirname, "../../fixtures/cli");
execFileSync(process.env.COMMON_LAYOUTS, [join(root, "captures_startup"), join(root, "arithmetic_order")], {
  stdio: "inherit",
});
