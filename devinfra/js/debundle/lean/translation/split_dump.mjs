// The ESTree and CoreJS inputs share a parser and scope analysis.
// `model/differential.mjs` uses both views.
import { acorn, eslintScope } from "./parser.mjs";
import { dumpParsed } from "./annotated_estree.mjs";
import { parseModule, topLevelStatements } from "./scope_metadata.mjs";
import { coreFromParsed, toCore } from "../model/to_core.mjs";

/** The footprint input and CoreJS program share a parse, including the
 * identity of every identifier used for opaque closure capture. */
export function splitInputs(code, options = {}) {
  const parsed = parseModule(code, acorn.parse, eslintScope);
  const units = topLevelStatements(parsed.ast);
  return { dump: dumpParsed(parsed), core: coreFromParsed(parsed, options, units), units };
}

/** The bundle `code` as the model's syntax, with the statements outside the fragment opaque (`model/to_core.mjs`). */
export const coreOf = (code, options = {}) => toCore(code, { ...options, opaque: eslintScope });
