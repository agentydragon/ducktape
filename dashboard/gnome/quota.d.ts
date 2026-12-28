// Type-only shim for the flattened import in the importing module:
// the shipped zip flattens every module to the root, so runtime code
// imports "./quot.js"; tsc resolves that
// relative to this file, so re-export from the real package path.
export { QuotaIndicator } from "../quota/quota.js";
