const trace = [];
const a = new Proxy({ nested: { [trace.push("a")]() {} } }, {});
const b = new Proxy({ nested: { [trace.push("b")]() {} } }, {});
const c = new Proxy({ nested: { [trace.push("c")]() {} } }, {});
export { trace, a, b, c };
