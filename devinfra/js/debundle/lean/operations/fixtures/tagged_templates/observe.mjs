import { a, b, bar, c, count, d, repeated, result } from "./consumer.mjs";

console.log(a === b, a === c, count);
console.log(JSON.stringify([a, a.raw, c, c.raw]));
console.log(Object.isFrozen(a), Object.isFrozen(a.raw), Object.keys(a).join());
console.log(d === repeated, JSON.stringify([d, d.raw]), d[0] === undefined);
console.log(result, bar);
