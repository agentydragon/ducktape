import { aliases, index, pattern, sections, startup } from "./entry.mjs";
console.log(...startup);
console.log(index.sections === sections, index.aliases === aliases, index.pattern === pattern, index.count);
sections[1].items.push("tree");
console.log(JSON.stringify(index.sections), Object.getPrototypeOf(pattern) === RegExp.prototype);
pattern.lastIndex = 3;
console.log(index.pattern.lastIndex);
