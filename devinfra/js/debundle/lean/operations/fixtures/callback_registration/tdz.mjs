import { register } from "./host.mjs";

export function read() {
  return value;
}

register(read);
let value = false;
