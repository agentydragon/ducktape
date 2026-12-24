const first = step(2);
import "./effect.mjs";
import { step, value } from "./provider.mjs";
const second = step(3);
export const result = [first, second, value];
