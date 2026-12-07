console.log("before");
var Kind = ((record) => (
  (record[(record.low = 0)] = "low"),
  (record.description = "example"),
  (record[(record.high = 4.5)] = "high"),
  record
))(Kind || {});
console.log(Object.keys(Kind).join(","), Object.getPrototypeOf(Kind) === Object.prototype);
export { Kind };
