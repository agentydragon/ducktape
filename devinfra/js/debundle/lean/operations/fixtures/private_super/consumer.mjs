import { Base, Child, log, startup } from "./entry.mjs";
console.log(...startup);
const child = new Child();
console.log(log.join(","), child.run(), Child.describe());
Base.prototype.greet = function () {
  return "patched";
};
Base.make = function () {
  return "remade";
};
console.log(child.run(), Child.describe());
