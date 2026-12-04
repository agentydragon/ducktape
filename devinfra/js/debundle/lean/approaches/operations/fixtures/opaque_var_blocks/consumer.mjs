import { bump, counter, parsed, rescale, scaled } from "./entry.mjs";
console.log(counter, scaled, JSON.stringify(parsed));
bump();
rescale(3);
console.log(counter, scaled);
