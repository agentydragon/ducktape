import { escape, high, label, pattern, word } from "./entry.mjs";
const units = (text) => Array.from({ length: text.length }, (_, i) => text.charCodeAt(i).toString(16)).join(" ");
console.log(units(high), "|", units(escape), "|", units(pattern), "|", units(word), "|", label);
console.log(new RegExp(high).test("\uD83D"), new RegExp(escape).test("\\\uDE00"), new RegExp(pattern).test("\\abc"));
