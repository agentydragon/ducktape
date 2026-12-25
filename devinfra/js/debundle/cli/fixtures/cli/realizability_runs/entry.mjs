const trace = { text: "before" };
const first = trace.text;
trace.text += ":middle";
const second = trace.text;
trace.text += ":after";
export { trace, first, second };
