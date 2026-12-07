Object.defineProperty(Object.prototype, "unrelated", { value: "allowed" });
console.log("before");
var Kind = ((record) => ((record.first = "one"), (record.second = "two"), (record.third = "three"), record))(
  Kind || {}
);
console.log(Object.keys(Kind).join(","), Object.getPrototypeOf(Kind) === Object.prototype, Kind.unrelated);
export { Kind };
