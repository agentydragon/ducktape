const registry = { parse: undefined };
const installed = (registry.parse = (value) => "color:" + value);
const parse = registry.parse;
export { installed, parse };
