import { Derived, limit } from "./vendor.mjs";

export class Widget extends Derived {
  name() {
    return `widget ${super.name()}`;
  }
  open() {
    return import("./sibling.mjs");
  }
}
export const size = 4;
console.log("entry", new Widget().name(), size + limit);
