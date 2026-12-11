const isA = (x) => x.kind === "a" || isB(x.parent);
console.log("a ready");
const isB = (x) => x.kind === "b" && isA(x.child);
console.log("b ready");
export const result = isA({ kind: "b", parent: { kind: "b", child: { kind: "a" } } });
