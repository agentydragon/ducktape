const tag = 7;
export const trace = [];
let registered;
function register(callback) {
  registered = callback;
  trace.push("register");
}
if (tag) {
  register(() => tag);
}
{
  let tag = 1;
  tag++;
  trace.push("block", tag);
}
try {
  trace.push("raise");
  throw 4;
} catch (tag) {
  // Exercise assignment to the catch-local shadow of the extracted tag.
  // eslint-disable-next-line no-ex-assign
  tag++;
  trace.push("catch", tag);
} finally {
  trace.push("finally", tag);
  trace.push("callback", registered());
}
export const result = tag;
