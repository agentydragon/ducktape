const events = [];
function record(label, value) {
  events.push(label);
  return value;
}
const target = { [record("target-key", "value")]: 3 };
const handlerTarget = {
  [record("handler-key", "get")](object, key) {
    events.push("trap:" + key);
    return object[key];
  },
};
const handler = new Proxy(handlerTarget, {
  get(target, key) {
    events.push("lookup:" + key);
    return target[key];
  },
});
const proxy = new Proxy(target, handler);
const constructed = events.join(",");
function read() {
  return proxy.value;
}
function observedEvents() {
  return events.join(",");
}
export { target, handler, proxy, constructed, read, observedEvents as events };
