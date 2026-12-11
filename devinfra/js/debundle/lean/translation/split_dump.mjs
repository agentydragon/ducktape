import { toCore } from "../model/to_core.mjs";
import { eslintScope } from "../frontend/parser.mjs";

/** The bundle `code` as the model's syntax, with the statements outside the fragment opaque (`model/to_core.mjs`). */
export const coreOf = (code, options = {}) => toCore(code, { ...options, opaque: eslintScope });
