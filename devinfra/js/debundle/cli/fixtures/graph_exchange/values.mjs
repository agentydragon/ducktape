import { trace } from "./trace.mjs";

const left = 6 * 7;
const middle = 2 + 3;
const right = 3 * 4;
trace.push("values", left, middle, right);
export const total = left + middle + right;
export { trace };
