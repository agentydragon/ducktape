import { first, keys, ready, registered, second } from "./entry.mjs";

console.log(ready, first !== second, first !== registered, second !== registered);
console.log(first.description, second.description, Symbol.keyFor(first), Symbol.keyFor(registered));
console.log(keys[first], keys[second], keys[Symbol.for("brand")]);
