import { readFileSync } from "node:fs";

// gen_inputs.py maps staged chunk IDs to their original bundle paths.
export function readChunkPaths(inputs) {
  const jsList = inputs.split(" ").find((file) => file.endsWith("/js-files.txt"));
  return new Map(
    readFileSync(jsList, "utf8")
      .trimEnd()
      .split("\n")
      .map((line) => line.split("\t"))
      .map(([staged, built = staged]) => [staged.replace(/\.js$/, ""), built])
  );
}
