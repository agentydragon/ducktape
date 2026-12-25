const receiver = {
  get bar() {
    process.stdout.write("read bar\n");
    return function (...args) {
      process.stdout.write(JSON.stringify({ sameReceiver: this === receiver, args }) + "\n");
    };
  },
};

Object.defineProperty(globalThis, "foo", {
  get() {
    process.stdout.write("read foo\n");
    return receiver;
  },
});
