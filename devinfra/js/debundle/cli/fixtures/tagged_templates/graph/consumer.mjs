import { bar, one } from "./provider/entry.mjs";

const tag = (strings, value) => [strings, value];
export const result = one(tag, 1);
export { bar };
