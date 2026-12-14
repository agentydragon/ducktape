/* global hook */
Object.defineProperty(Object.prototype, "unrelated", { value: "allowed" });
hook("before");
var Kind = ((record) => ((record.first = "one"), (record.second = "two"), (record.third = "three"), record))(
  Kind || {}
);
hook(Object.keys(Kind).join(","), Object.getPrototypeOf(Kind) === Object.prototype, Kind.unrelated);
export { Kind };
