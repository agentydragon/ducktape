import { base, child, greeting } from "./entry.mjs";
console.log(greeting);
console.log(child.deferred()(), child.rename("own"), base.name, Object.hasOwn(child, "name"));
// `super` follows the home object's current prototype, not the receiver's.
const borrowed = { greet: child.greet, name: "borrowed" };
console.log(borrowed.greet());
base.greet = function () {
  return "patched " + this.name;
};
console.log(child.greet());
Object.setPrototypeOf(child, {
  greet() {
    return "other";
  },
});
console.log(child.greet(), borrowed.greet());
