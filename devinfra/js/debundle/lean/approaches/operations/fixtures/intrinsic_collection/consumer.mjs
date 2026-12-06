import "./setup.mjs";
import { WM, M, S, WS, ARG, FOO } from "./entry.mjs";

const key = {};
WM.set(key, 1);
M.set("k", 2);
S.add(3);
WS.add(key);
console.log(
  Object.getPrototypeOf(WM) === WeakMap.prototype,
  WM.get(key),
  M.get("k"),
  [...S],
  WS.has(key),
  Object.prototype.toString.call(M),
  ARG instanceof WeakMap,
  FOO.made
);
