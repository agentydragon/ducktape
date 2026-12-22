const trace = [];
const a = { nested: { [trace.push("a")]() {} } };
const b = { nested: { [trace.push("b")]() {} } };
const c = { nested: { [trace.push("c")]() {} } };
export { trace, a, b, c };
