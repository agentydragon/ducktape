import assert from "node:assert/strict";
import { surface } from "./public_surface.mjs";

function api(keys, enumerable) {
  class Example {}
  for (const key of keys) Object.defineProperty(Example.prototype, key, { value: 1, enumerable });
  Object.defineProperty(Example.prototype, "lazy", {
    get() {
      throw new Error("getter ran");
    },
  });
  return { Example };
}

const ordered = surface(api(["a", "b"], false));
assert.deepEqual(ordered, surface(api(["a", "b"], false)));
assert.notDeepEqual(ordered, surface(api(["b", "a"], false)));
assert.notDeepEqual(ordered, surface(api(["a", "b"], true)));
