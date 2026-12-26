// The syntax inventory agrees with the parser: every form's witness snippet parses and is found by the form's own predicate.
import assert from "node:assert/strict";
import { FORMS, NODE_TYPES, featuresOf, parseModule } from "./syntax_inventory.mjs";

const seen = new Set();
for (const form of FORMS) {
  const { types, forms } = featuresOf(parseModule(form.snippet));
  assert(forms.has(form.name), `form ${form.name} is not found in its snippet ${form.snippet}`);
  for (const type of types.keys()) seen.add(type);
}
const listed = new Set(NODE_TYPES.map(([type]) => type));
assert.deepEqual(
  [...seen].filter((type) => !listed.has(type)),
  [],
  "node types the snippets have and the list lacks"
);
// `WithStatement` is a sloppy-mode statement: no module has it.
assert.deepEqual(
  [...listed].filter((type) => !seen.has(type)),
  ["WithStatement"]
);
assert.equal(new Set(FORMS.map((f) => f.name)).size, FORMS.length, "duplicate form names");
