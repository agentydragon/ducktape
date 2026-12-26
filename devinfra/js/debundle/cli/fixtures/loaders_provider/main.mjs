import { sA, sB } from "./provider_module.mjs";
function makeConfig() {
  return { propKeyA: sA, propKeyB: sB };
}
export const result = makeConfig().propKeyA + ":" + makeConfig().propKeyB;
export { makeConfig };
