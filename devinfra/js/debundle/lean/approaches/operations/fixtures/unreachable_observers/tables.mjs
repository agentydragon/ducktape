// The prologue stays first. The three declarations move into their own module
// ahead of it, although `later.mjs` links hoisted functions that read two of
// them and capture each other.
!(function () {
  var root = "undefined" != typeof globalThis ? globalThis : {};
  root.registry = root.registry || {};
  root.registry.prologue = "registered";
})();
const tab = "library";
const items = ["library", "search"];
const sidebar = { name: "default", defaultTab: tab };
export { items, sidebar, tab };
