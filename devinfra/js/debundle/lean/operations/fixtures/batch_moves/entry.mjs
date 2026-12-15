const a = 7;
const b = {
  value: a * 6,
  trace: "",
  record(step) {
    this.trace += step;
  },
};
b.record("ready " + b.value);
const late = b.record(", late");
export const result = b.value;
export const trace = b.trace;
export { late };
