import { label, registry } from "./entry.mjs";
const value = new registry.Derived(3);
console.log(label, value.describe(), value instanceof registry.Derived);
