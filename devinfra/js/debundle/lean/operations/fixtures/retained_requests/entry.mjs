import { order, record, unit } from "./shared.mjs";

const first = (record("first"), unit);
const second = (record("second"), unit + 1);
const third = first + 2;
record("entry");
export { order, second, third };
