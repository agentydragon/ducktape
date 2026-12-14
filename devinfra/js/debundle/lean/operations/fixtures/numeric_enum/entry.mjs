/* global hook */
hook("before");
var Kind = ((record) => (
  (record[(record.low = 0)] = "low"),
  (record.description = "example"),
  (record[(record.high = 4.5)] = "high"),
  record
))(Kind || {});
hook(Object.keys(Kind).join(","), Object.getPrototypeOf(Kind) === Object.prototype);
export { Kind };
