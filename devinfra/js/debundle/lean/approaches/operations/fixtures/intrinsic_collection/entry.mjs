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
export { WM, M, S, WS, ARG, FOO };
