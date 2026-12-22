class Backend {
  constructor() {
    this.tag = "B";
  }
}
let currentLogger;
function setLogger(value) {
  currentLogger = value;
}
setLogger(new Backend());
export { Backend, currentLogger, setLogger };
