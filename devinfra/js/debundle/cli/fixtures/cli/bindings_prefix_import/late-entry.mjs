const first = step(2);
import "./late-before-effect.mjs";
import { step, value } from "./late-provider.mjs";
const second = step(3);
import "./late-effect.mjs";
export const result = [first, second, value];
