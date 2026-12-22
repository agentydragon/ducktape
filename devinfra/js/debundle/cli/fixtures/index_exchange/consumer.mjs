import { categories, emojis, index } from "./entry.mjs";

console.log(JSON.stringify(globalThis.registry));
console.log(index.categories === categories, index.emojis === emojis, index.version);
index.categories.push({ id: "symbols", items: [] });
console.log(categories.length, Object.keys(index.emojis).join(" "));
