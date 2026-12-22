/* global register, decide, report */
const grant = 7;
let live = 0;
const deny = 2;
function receive(next) {
  live = next;
  return live;
}

async function observe() {
  await 0;
  report(live);
}

const registered = register(receive);
const watch = observe();
const permitted = decide(grant);
if (!permitted) receive(deny);
export { registered, watch, live as current, receive as send };
