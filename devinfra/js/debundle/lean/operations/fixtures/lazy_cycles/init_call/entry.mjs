const isB = (x) => x.kind === "b" && isA(x.child);
const isA = (x) => x.kind === "a" || isB(x.parent);
const seen = isA({ kind: "x", parent: { kind: "b", child: { kind: "a" } } });
export const observed = ["seen", seen];
