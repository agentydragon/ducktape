class Base {
  name() {
    return "base";
  }
}
class Derived extends Base {
  name() {
    return `derived ${super.name()}`;
  }
  load() {
    const request = () => import("./sibling.mjs");
    return [super.name(), request()];
  }
}
const asset = new URL("/static/x.js", import.meta.url).pathname;
const limit = 3;
console.log("vendor", new Derived().name(), asset, limit);
export { asset, Base, Derived, limit };
