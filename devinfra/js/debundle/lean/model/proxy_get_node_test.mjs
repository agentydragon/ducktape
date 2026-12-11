import assert from "node:assert/strict";

const proxyPrototype = new Proxy(
  {},
  {
    get(_target, _key, receiver) {
      return receiver;
    },
  }
);
const target = Object.create(proxyPrototype);
const wrapper = new Proxy(target, {});
assert.equal(wrapper.answer, wrapper);

const getMethod = (_target, _key, receiver) => receiver;
const handlerPrototype = new Proxy(
  {},
  {
    get() {
      return getMethod;
    },
  }
);
const handler = Object.create(handlerPrototype);
const wrappedHandler = new Proxy({}, handler);
assert.equal(wrappedHandler.answer, wrappedHandler);

let prototype = {};
for (let i = 0; i < 33; i += 1) {
  prototype = new Proxy(Object.create(prototype), {});
}
assert.equal(prototype.answer, undefined);
