import assert from "node:assert/strict";

const calls = [];
const target = { answer: 1 };
const handler = {
  set(actualTarget, key, value, receiver) {
    calls.push({ actualTarget, key, value, receiver, thisValue: this });
    return 1;
  },
};
const wrapper = new Proxy(target, handler);
wrapper.answer = 2;
assert.deepEqual(calls, [{ actualTarget: target, key: "answer", value: 2, receiver: wrapper, thisValue: handler }]);
assert.equal(target.answer, 1);

const forwardedTarget = { answer: 1 };
const forwarded = new Proxy(forwardedTarget, {});
forwarded.answer = 2;
forwarded.created = 3;
assert.equal(forwardedTarget.answer, 2);
assert.equal(forwardedTarget.created, 3);

let inheritedHandlerCalled = false;
const inheritedHandler = Object.create({
  set(_target, _key, _value, receiver) {
    inheritedHandlerCalled = receiver === inheritedWrapper;
    return true;
  },
});
const inheritedWrapper = new Proxy({}, inheritedHandler);
inheritedWrapper.answer = 4;
assert.equal(inheritedHandlerCalled, true);

let prototypeReceiver;
const proxyPrototype = new Proxy(
  {},
  {
    set(_target, _key, _value, receiver) {
      prototypeReceiver = receiver;
      return true;
    },
  }
);
const inheritedTarget = Object.create(proxyPrototype);
const wrapperWithProxyPrototype = new Proxy(inheritedTarget, {});
wrapperWithProxyPrototype.answer = 5;
assert.equal(prototypeReceiver, wrapperWithProxyPrototype);

const rejecting = new Proxy({}, { set: () => 0 });
assert.throws(() => {
  rejecting.answer = 6;
}, TypeError);

const fixedTarget = Object.defineProperty({}, "fixed", {
  value: 1,
  writable: false,
  configurable: false,
});
const violating = new Proxy(fixedTarget, { set: () => true });
assert.throws(() => {
  violating.fixed = 2;
}, TypeError);

let nested = {};
for (let i = 0; i < 33; i += 1) {
  nested = new Proxy(Object.create(nested), {});
}
nested.answer = 7;
assert.equal(nested.answer, 7);
