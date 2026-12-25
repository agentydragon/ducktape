const state = {};
state.ready = true;
var first = Symbol("brand");
const second = Symbol("brand");
export const registered = Symbol.for("brand");
export const keys = { [first]: 1, [second]: 2, [registered]: 3 };
export const ready = state.ready;
export { first, second };
