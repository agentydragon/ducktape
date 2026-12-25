import { base, child, greeting } from "./entry.mjs";
console.log(greeting);
console.log(child.deferred()(), child.rename("own"), base.name, Object.hasOwn(child, "name"));
// `super` follows the home object's current prototype, not the receiver's.
const borrowed = { greet: child.greet, name: "borrowed", adjust: child.adjust, seed: 4, score: 99 };
function adjust(parent) {
  console.log(
    borrowed.adjust(2),
    borrowed.seen,
    borrowed.score,
    Object.hasOwn(child, "seen"),
    Object.hasOwn(parent, "seen")
  );
}
console.log(borrowed.greet());
adjust(base);
base.greet = function () {
  return "patched " + this.name;
};
console.log(child.greet());
const other = {
  greet() {
    return "other";
  },
  get score() {
    return this.seed + 10;
  },
  set score(value) {
    this.seen = value * 10;
  },
};
Object.setPrototypeOf(child, other);
console.log(child.greet(), borrowed.greet());
adjust(other);
