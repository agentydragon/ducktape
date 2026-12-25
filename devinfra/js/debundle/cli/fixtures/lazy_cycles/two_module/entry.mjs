const log = [];
const isA = (x) => x.kind === "a" || isB(x.parent);
log.push("a ready");
const isB = (x) => x.kind === "b" && isA(x.child);
log.push("b ready");
export const result = isA({ kind: "b", parent: { kind: "b", child: { kind: "a" } } });
export { log };
