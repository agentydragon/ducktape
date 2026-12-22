import { execFileSync } from "node:child_process";
import { test } from "node:test";

test("the reached product and assignment exchange at the evaluator and machine budgets", () => {
  execFileSync(process.env.CUT_RUNNER, [process.env.SOURCE], { stdio: "inherit" });
});
