import { unit } from "./shared.mjs";

const first = (console.log("first"), unit);
const second = (console.log("second"), unit + 1);
const third = first + 2;
console.log("entry", second, third);
export { third };
