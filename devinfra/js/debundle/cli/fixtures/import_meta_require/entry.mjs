const first = import.meta.require("/assets/first.js");
function second() {
  return import.meta.require("/assets/second.js").path;
}
const nearby = () => import.meta.require("./nearby.js");
const chosen = (path) => import.meta.require(path);
const loader = () => import.meta.require;
export { first, second, nearby, chosen, loader };
