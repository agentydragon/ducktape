/* global register, decide, report, retry */
function first() {
  return 7;
}
let live = null;
function denied() {
  return 7;
}
function write(token) {
  live = token;
  return token();
}
function last() {
  return 7;
}

async function observe() {
  await 0;
  report(live);
  const result = retry(last);
  report(live);
  return result;
}

const registration = register(write);
const watch = observe();
const permitted = decide(first);
if (!permitted) write(denied);
export { registration, watch, live as current, live as mirror, write as send, first, denied, last };
