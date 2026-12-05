// An init-time array write, common in bundles (registries, plugin lists).
const registry = [];
registry.push("first");
console.log("after push");
const table = { kind: "table" };
export const result = [registry, table];
