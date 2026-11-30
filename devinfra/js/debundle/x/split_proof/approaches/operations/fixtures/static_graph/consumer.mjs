import "./before.mjs";
import { advance, current } from "./lib/provider.mjs";

console.log("consumer starts", current);
advance();
console.log("after first call", current);
advance();
console.log("after second call", current);
export { current };
