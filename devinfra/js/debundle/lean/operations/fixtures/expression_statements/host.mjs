globalThis.record = (value) => console.log("record", value);
globalThis.observer = {
  get value() {
    console.log("read value");
    return 19;
  },
  set value(value) {
    console.log("write value", value);
  },
  set copied(value) {
    console.log("write copied", value);
  },
};
