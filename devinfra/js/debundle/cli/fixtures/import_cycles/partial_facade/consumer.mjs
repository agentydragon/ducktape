import * as entry from "./entry.mjs";
import { log } from "./log.mjs";

for (const line of log) console.log(line);
console.log(Object.keys(entry).join(","), entry.read === entry.readAlias, entry.read());
entry.bump();
console.log(entry.read(), entry.readAlias());
