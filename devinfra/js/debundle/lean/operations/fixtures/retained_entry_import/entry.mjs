var log = [];
var first = log.push("first");
var second = log.push("second");
var useFirst = () => first;
export default [useFirst(), second, log.join(",")];
