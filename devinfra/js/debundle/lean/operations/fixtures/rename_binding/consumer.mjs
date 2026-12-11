import { bump, config, result } from "./entry.mjs";

console.log(bump(), bump(), config.total, result, bump.name);
