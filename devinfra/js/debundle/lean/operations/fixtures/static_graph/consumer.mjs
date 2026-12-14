import { record, trace } from "./before.mjs";
import { advance, current } from "./lib/api.mjs";

record("consumer starts " + current);
advance();
record("after first call " + current);
advance();
record("after second call " + current);
export { current, trace };
