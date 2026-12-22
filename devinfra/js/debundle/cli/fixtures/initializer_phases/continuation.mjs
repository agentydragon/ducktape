import { configure, createContext, createIcon, phases } from "./runtime.mjs";

configure();
const context = createContext();
context.readTail = () => tail;
const icon = createIcon(context);
const tail = { value: "continuation" };
phases.push("continuation");

export function readContext() {
  return context;
}

export function readIcon() {
  return icon;
}

export function readTail() {
  return tail;
}
