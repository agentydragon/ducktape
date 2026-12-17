const log = [];
class Base {
  greet() {
    return "base";
  }
  static make() {
    return "made";
  }
  get value() {
    return this.stored ?? 0;
  }
  set value(x) {
    this.stored = x * 2;
  }
}
class Child extends Base {
  #greet() {
    return super.greet() + "!";
  }
  get #length() {
    return super.greet().length;
  }
  set #length(x) {
    super.value = x;
  }
  static #make() {
    return super.make() + "?";
  }
  static get #kind() {
    return super.make().length;
  }
  run() {
    this.#length = 3;
    return this.#greet() + " " + this.#length + " " + this.value;
  }
  static describe() {
    return Child.#make() + " " + Child.#kind;
  }
  static {
    log.push(Child.describe(), new Child().run());
  }
}
export const startup = [log.join(",")];
export { Base, Child, log };
