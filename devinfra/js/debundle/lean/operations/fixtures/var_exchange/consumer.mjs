import { trace } from "./startup.mjs";
import { total } from "./values.mjs";

trace.order = trace.order + " consumer";
export const order = trace.order;
export { total };
