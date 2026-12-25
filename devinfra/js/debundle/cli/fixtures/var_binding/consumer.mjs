import { alias, bump, initial, saved, value } from "./entry.mjs";
console.log(...initial);
console.log(saved, alias === value, [...value]);
bump();
console.log(saved, alias === value, [...value]);
