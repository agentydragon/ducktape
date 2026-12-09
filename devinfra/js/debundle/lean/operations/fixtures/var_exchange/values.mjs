import { trace } from "./startup.mjs";

var left = 6 * 7;
let middle = 2 + 3;
const bonus = 1;
var right = 3 * 4;
trace.order = trace.order + " values";
export const total = left + middle + bonus + right;
