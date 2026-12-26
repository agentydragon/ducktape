let trace = "";
trace += "before";
const snapshot = (trace += ":middle");
trace += ":after";
export { trace, snapshot };
