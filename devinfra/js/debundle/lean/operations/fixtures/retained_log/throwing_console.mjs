const receiver = {
  get log() {
    process.stdout.write("read log\n");
    return function (...args) {
      process.stdout.write(JSON.stringify({ sameReceiver: this === receiver, args }) + "\n");
      throw new RangeError("host stopped initialization");
    };
  },
};

Object.defineProperty(globalThis, "console", {
  configurable: true,
  get() {
    process.stdout.write("read console\n");
    return receiver;
  },
});
