import { record } from "./source.mjs";
import { events } from "./events.mjs";
const first = (events.order += ":first");
const second = record();
export { first, second };
