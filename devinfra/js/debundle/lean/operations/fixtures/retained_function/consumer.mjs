import { collect, count } from "./entry.mjs";
console.log(count, collect({ a: true, b: false }), count);
console.log(collect({ a: true, b: true }), count);
