const receiver = {
  callback: undefined,
  register(callback) {
    if (this !== receiver) throw new TypeError("register lost its receiver");
    this.callback = callback;
    console.log("registered", callback());
    return callback() + 3;
  },
  finish() {
    if (this !== receiver) throw new TypeError("finish lost its receiver");
    const value = this.callback();
    console.log("finished", value);
    return value;
  },
};

globalThis.runtimeHost = receiver;
