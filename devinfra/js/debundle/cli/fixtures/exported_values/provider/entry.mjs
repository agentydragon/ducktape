import collect from "./collect.mjs";
function unique(items) {
  return [...collect(items)];
}
export default unique;
