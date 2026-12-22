const receiver = {
  get method() {
    process.stdout.write("read method\n");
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

globalThis.key = () => {
  process.stdout.write("call key\n");
  return "method";
};
