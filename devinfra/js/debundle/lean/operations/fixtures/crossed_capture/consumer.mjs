import { helper, observer, unrelated } from "./entry.mjs";

console.log(observer(5), unrelated(), helper.name, observer.name);
