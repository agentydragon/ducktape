import "./startup.mjs";
import { total, trace } from "./values.mjs";

trace.push("consumer", total);
export { total, trace };
