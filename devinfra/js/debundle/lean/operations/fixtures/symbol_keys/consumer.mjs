import { Catalog, empty, names } from "./entry.mjs";
const catalog = new Catalog();
for (const name of catalog) console.log(name);
console.log([...catalog].join(","), Catalog.itemCount, Catalog.label);
console.log(Object.prototype.toString.call(catalog), Object.keys(empty).length, names.length);
