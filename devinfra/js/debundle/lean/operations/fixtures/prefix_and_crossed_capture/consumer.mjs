import { helper, observer, retained } from "./entry.mjs";

console.log(retained(4), observer(4), helper.name);
