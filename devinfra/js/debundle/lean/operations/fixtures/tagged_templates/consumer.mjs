import { bar, invalid, member, one, two } from "./entry.mjs";

const seen = new Set();
const tag = (strings) => {
  seen.add(strings);
  return strings;
};
const a = one(tag, 1);
const b = one(tag, 2);
const c = two(tag);
const count = seen.size;
if (a !== b || a === c || count !== 2) throw new Error("template identity");
const d = invalid(tag);
const repeated = invalid(tag);
if (d !== repeated || seen.size !== 3) throw new Error("invalid template identity");
const foo = {
  tag(strings) {
    return this === foo && strings.raw[0];
  },
};
const result = member(foo);

export { a, b, c, count, d, repeated, result, bar };
