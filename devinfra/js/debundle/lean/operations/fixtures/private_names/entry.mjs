const log = [];
function note(label) {
  log.push(label);
  return label;
}
note("start");
class Counter {
  #count = 0;
  static #instances = 0;
  static #track(counter) {
    Counter.#instances += 1;
    return counter;
  }
  constructor() {
    Counter.#track(this);
  }
  #step() {
    return 1;
  }
  get count() {
    return this.#count;
  }
  increment() {
    this.#count += this.#step();
    return this;
  }
  static get instances() {
    return Counter.#instances;
  }
  static owns(o) {
    return #count in o;
  }
  static read(o) {
    return o.#count;
  }
  static {
    note("counter " + (#count in Counter) + " " + (#instances in Counter));
  }
}
class Base {
  constructor(name) {
    this.name = name;
  }
  describe() {
    return "base " + this.name;
  }
}
class Derived extends Base {
  #suffix;
  constructor(name) {
    super(name);
    this.#suffix = "!";
  }
  describe() {
    return super.describe() + this.#suffix;
  }
  static owns(o) {
    return #suffix in o;
  }
}
function branded() {
  return class {
    #brand = true;
    static owns(o) {
      return #brand in o;
    }
  };
}
const First = branded();
const Second = branded();
class Gauge {
  static #made = 0;
  #celsius = 0;
  get #fahrenheit() {
    return (this.#celsius * 9) / 5 + 32;
  }
  set #fahrenheit(value) {
    this.#celsius = ((value - 32) * 5) / 9;
  }
  get #label() {
    return "gauge";
  }
  static get #count() {
    return Gauge.#made;
  }
  constructor(fahrenheit) {
    Gauge.#made += 1;
    this.#fahrenheit = fahrenheit;
  }
  read() {
    return this.#label + " " + this.#celsius + " " + this.#fahrenheit;
  }
  relabel() {
    this.#label = "other";
  }
  static count() {
    return Gauge.#count;
  }
  static owns(o) {
    return #fahrenheit in o;
  }
  static {
    note(new Gauge(50).read());
  }
}
note("done");
export { Base, Counter, Derived, First, Gauge, Second, log };
