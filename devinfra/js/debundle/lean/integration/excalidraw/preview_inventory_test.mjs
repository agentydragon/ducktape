import assert from "node:assert/strict";
import { placement, units, verify } from "./preview_inventory.mjs";

// A re-export can expose the expected name while housing no implementation.
const [node] = units('const a = () => import("./lazy.js"), b = 0;');
const check = (text) => verify([{ node, ordinal: 0 }], text, "part/load.mjs", "main.js", new Map([["a", "load"]]));
assert.throws(() => check('export { load } from "./init.js";'), assert.AssertionError);
assert.throws(() => check('export const load = () => import("./lazy.js");'), /body mismatch/);
assert.throws(() => check('const wrong = () => import("../lazy.js");'), assert.AssertionError);
assert.equal(check('export const load = () => import("../lazy.js");')[0].binding, "load");

const home = { moved: true, chunk: "entry", location: "lib/Range.ts:4:8" };
assert.equal(placement({ ...home, file: "entry/lib/range.mjs" }), "home");
assert.equal(placement({ ...home, file: "entry/lib/range/start.mjs" }), "fragment");
assert.equal(placement({ ...home, file: "entry/lib/ranges/start.mjs" }), "other");
