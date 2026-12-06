const state = {};
state.ready = true;
export var first = Symbol("brand");
export const second = Symbol("brand");
export const registered = Symbol.for("brand");
export const keys = { [first]: 1, [second]: 2, [registered]: 3 };
export const ready = state.ready;
