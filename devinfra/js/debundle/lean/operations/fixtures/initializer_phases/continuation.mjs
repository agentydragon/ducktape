import { configure, createContext, createIcon } from "./runtime.mjs";

configure();
const context = createContext();
context.readTail = () => tail;
const icon = createIcon(context);
const tail = { value: "continuation" };
console.log("continuation");

export function readContext() {
  return context;
}

export function readIcon() {
  return icon;
}

export function readTail() {
  return tail;
}
