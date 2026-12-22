import { execFileSync } from "node:child_process";
import { test } from "node:test";

test("enabled arithmetic consumers see source binding records at their cut", () => {
  execFileSync(process.env.RUNNER, [process.env.SOURCE], { stdio: "inherit" });
});
