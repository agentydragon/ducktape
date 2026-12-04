import { bar, invalid, member, one, two } from "./entry.mjs";

const seen = new Set();
const tag = (strings) => {
  seen.add(strings);
  return strings;
};
const a = one(tag, 1);
const b = one(tag, 2);
const c = two(tag);
console.log(a === b, a === c, seen.size);
console.log(JSON.stringify([a, a.raw, c, c.raw]));
console.log(Object.isFrozen(a), Object.isFrozen(a.raw), Object.keys(a).join());
const d = invalid(tag);
console.log(d === invalid(tag), JSON.stringify([d, d.raw]), d[0] === undefined);
const foo = {
  tag(strings) {
    return this === foo && strings.raw[0];
  },
};
console.log(member(foo), bar);
