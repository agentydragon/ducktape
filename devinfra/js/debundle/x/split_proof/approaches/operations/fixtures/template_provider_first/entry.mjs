import { tag } from "./vendor.mjs";

export const label = () => tag`a${1}b`;
export const limit = 2;
console.log("entry", label(), limit);
