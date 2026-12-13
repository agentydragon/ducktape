import { configure, createContext, createIcon } from "./runtime.mjs";

configure();
const context = createContext();
const icon = createIcon(context);

export function readContext() {
  return context;
}

export function readIcon() {
  return icon;
}
