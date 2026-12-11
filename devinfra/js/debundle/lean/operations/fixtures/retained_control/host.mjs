let registered;
globalThis.enabled = true;
globalThis.register = (callback) => {
  registered = callback;
  console.log("register");
};
globalThis.raise = () => {
  console.log("raise");
  throw 4;
};
globalThis.report = console.log;
globalThis.runCallback = () => console.log("callback", registered());
