import * as entry from "./entry.mjs";

console.log(Object.keys(entry).join(","), entry.read === entry.readAlias, entry.read());
entry.bump();
console.log(entry.read(), entry.readAlias());
