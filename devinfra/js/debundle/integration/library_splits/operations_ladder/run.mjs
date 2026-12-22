import { mkdirSync } from "node:fs";
import path from "node:path";
import { replayD3Shape } from "./d3_shape.mjs";

const [output, selection = "d3-shape", extra] = process.argv.slice(2);
if (!output || !path.isAbsolute(output) || selection !== "d3-shape" || extra !== undefined) {
  throw new Error("usage: operations_ladder ABSOLUTE_OUTPUT [d3-shape]");
}
mkdirSync(output);
const { verdict } = await replayD3Shape(output);
console.log(selection, verdict);
if (verdict.status === "rejected") process.exitCode = 1;
