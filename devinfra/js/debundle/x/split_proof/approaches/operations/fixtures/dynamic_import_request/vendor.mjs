export class Base {
  name() {
    return "base";
  }
}
export class Derived extends Base {
  name() {
    return `derived ${super.name()}`;
  }
  load() {
    const request = () => import("./sibling.mjs");
    return [super.name(), request()];
  }
}
export const asset = new URL("/static/x.js", import.meta.url).pathname;
export const limit = 3;
console.log("vendor", new Derived().name(), asset, limit);
