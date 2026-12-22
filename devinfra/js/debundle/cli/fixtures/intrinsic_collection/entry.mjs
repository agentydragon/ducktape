/* global Foo */
!(function () {
  console.log("prologue");
})();
var WM = new WeakMap();
var M = new Map();
var S = new Set();
var WS = new WeakSet();
var ARG = new WeakMap([]);
var FOO = new Foo();
var RECORD = { pointers: new Map(), center: null, distance: null };
var ITERATED = {
  pointers: new Map({
    *[Symbol.iterator]() {
      console.log("iterating");
      yield ["key", 4];
    },
  }),
};
export { WM, M, S, WS, ARG, FOO, RECORD, ITERATED };
