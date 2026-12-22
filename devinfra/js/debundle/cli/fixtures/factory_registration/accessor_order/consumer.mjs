import assert from "node:assert/strict";
import { registry, later } from "./entry.mjs";

assert.deepEqual(Object.keys(registry), ["first", "second"]);
assert.equal(later, "ready");
assert.equal(registry.first, later);
assert.equal(registry.second, later);
