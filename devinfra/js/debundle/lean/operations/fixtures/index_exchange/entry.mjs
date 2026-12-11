// The prologue stays first in the entry. Each table moves into its own
// worker, then the index object over both moves into a third one. The entry
// imports all three, so they run before the prologue.
!(function () {
  var root = "undefined" != typeof globalThis ? globalThis : {};
  root.registry = root.registry || {};
  root.registry.prologue = "registered";
})();
const categories = [
  { id: "people", items: ["wave", "smile"] },
  { id: "nature", items: ["tree"] },
];
const emojis = { wave: "people", smile: "people", tree: "nature" };
const index = { categories: categories, emojis: emojis, version: 2 };
export { categories, emojis, index };
