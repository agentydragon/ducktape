import { alias, bump, saved, value } from "./entry.mjs";
console.log(saved, alias === value, [...value]);
bump();
console.log(saved, alias === value, [...value]);
