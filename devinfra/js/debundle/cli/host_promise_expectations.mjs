// What `builtins: [ecmascript]` puts in force.
export const ecmascriptPromises = [
  { id: "ecmascript", impliedBy: null },
  ...[
    "unreplaced_Math",
    "unreplaced_Symbol",
    "Object.defineProperty",
    "Object.defineProperties",
    "native_math_min",
    "unreplaced_Map",
    "unreplaced_Set",
    "unreplaced_WeakMap",
    "unreplaced_WeakSet",
  ].map((id) => ({ id, impliedBy: "ecmascript" })),
  { id: "native_object_freeze", impliedBy: null },
  { id: "ecmascript_global", impliedBy: null },
];

export function reportedHostPromises(verdict) {
  return verdict.hostPromises?.map(({ id, impliedBy }) => ({ id, impliedBy }));
}
