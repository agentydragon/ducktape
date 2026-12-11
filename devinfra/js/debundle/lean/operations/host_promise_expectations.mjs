export const ecmascriptPromises = [
  { id: "ecmascript", impliedBy: null },
  ...[
    "unreplaced-Math",
    "unreplaced-Symbol",
    "Object.defineProperty",
    "Object.defineProperties",
    "native-math-min",
    "unreplaced-Map",
    "unreplaced-Set",
    "unreplaced-WeakMap",
    "unreplaced-WeakSet",
  ].map((id) => ({ id, impliedBy: "ecmascript" })),
];

export function reportedHostPromises(verdict) {
  return verdict.hostPromises?.map(({ id, impliedBy }) => ({ id, impliedBy }));
}
