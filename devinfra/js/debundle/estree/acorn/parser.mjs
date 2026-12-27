import * as acorn from "acorn";
import * as astring from "astring";
import * as eslintScope from "eslint-scope";
import { dumpParsed } from "./annotated_estree.mjs";
import { parseModule } from "./scope_metadata.mjs";

export { acorn, astring, eslintScope };

export function dump(source, options) {
  return dumpParsed(parseModule(source, acorn.parse, eslintScope), options);
}
