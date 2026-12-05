import { atom, devStore, url } from "./entry.mjs";

const counter = atom(0);
counter.debugLabel = "counter";
console.log(String(counter), String(atom(1)), devStore, url.endsWith("/entry.mjs"));
