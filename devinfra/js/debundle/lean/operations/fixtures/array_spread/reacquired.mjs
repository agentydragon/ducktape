/* global hook */
hook("initialize");
const terms = ["name:", "path:", "type:"],
  prefixes = ["date:", ...terms];
export { prefixes };
