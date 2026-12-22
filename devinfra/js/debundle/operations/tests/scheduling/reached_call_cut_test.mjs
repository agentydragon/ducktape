import { execFileSync } from "node:child_process";
import { test } from "node:test";

test("exchange the call only across a marker disjoint from its captured write", () => {
  execFileSync(process.env.CALL_CUT, [process.env.CAPTURED_READER, process.env.CAPTURED_WRITER], { stdio: "inherit" });
});
